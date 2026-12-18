package scenarios

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	sr "github.com/ANRGUSC/stateright-frontends/go"
	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rtshim"
)

// ThreadState is the JSON-serializable snapshot of one cooperatively scheduled
// goroutine at a Stateright state boundary.
type ThreadState struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Point      string `json:"point"`
	HasBoolRes bool   `json:"has_bool_res,omitempty"`
	BoolResult bool   `json:"bool_result,omitempty"`
	RecvOK     bool   `json:"recv_ok,omitempty"`
	RecvVal    uint64 `json:"recv_val,omitempty"`
}

// SimState is the immutable Stateright model state. Steps holds the exact
// deterministic replay schedule from initial setup so two states with different
// goroutine-local stack variables (such as stop's local `pending` or
// unlockAndRun's local `seq`) are never unsoundly merged.
type SimState struct {
	Revision string           `json:"revision"`
	Scenario string           `json:"scenario"`
	Steps    []int            `json:"steps"`
	Now      int64            `json:"now"`
	Threads  []ThreadState    `json:"threads"`
	Timer    rt.TimerSnapshot `json:"timer"`

	// Scenario-level completion & outcome flags derived deterministically from replay.
	AllDone        bool   `json:"all_done"`
	Deadlocked     bool   `json:"deadlocked"`
	StopDone       bool   `json:"stop_done,omitempty"`
	StopResult     bool   `json:"stop_result,omitempty"`
	SecondOpDone   bool   `json:"second_op_done,omitempty"`
	SecondOpResult bool   `json:"second_op_result,omitempty"`
	ResetDone      bool   `json:"reset_done,omitempty"`
	ResetResult    bool   `json:"reset_result,omitempty"`
	RunnersStart   int    `json:"runners_started,omitempty"`
	RunnersDone    int    `json:"runners_done,omitempty"`
	RunnersTotal   int    `json:"runners_total,omitempty"`
	ResetsDone     int    `json:"resets_done,omitempty"`
	RecvDone       bool   `json:"recv_done,omitempty"`
	RecvGotValue   bool   `json:"recv_got_value,omitempty"`
	RecvValSeq     uint64 `json:"recv_val_seq,omitempty"`
	Diagnostic     string `json:"diagnostic,omitempty"`
}

// CanonicalKey uniquely identifies a SimState by its exact schedule prefix.
func (s SimState) CanonicalKey() string {
	var b strings.Builder
	b.WriteString(s.Revision)
	b.WriteByte(':')
	b.WriteString(s.Scenario)
	b.WriteByte(':')
	for i, step := range s.Steps {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(step))
	}
	return b.String()
}

// ShortSummary formats one compact line for CLI trace display.
func (s SimState) ShortSummary() string {
	var parts []string
	for _, t := range s.Threads {
		tag := fmt.Sprintf("%s=%s@%s", t.Name, t.Status, t.Point)
		if t.HasBoolRes {
			tag += fmt.Sprintf("(res=%v)", t.BoolResult)
		}
		if t.RecvOK {
			tag += fmt.Sprintf("(got=%d)", t.RecvVal)
		}
		parts = append(parts, tag)
	}
	summary := fmt.Sprintf(
		"when=%d seq=%d isSend=%d q=%d sent=%d cons=%d drain=%d | %s",
		s.Timer.When, s.Timer.Seq, s.Timer.IsSending,
		s.Timer.ChanQCount, s.Timer.SendsDelivered, s.Timer.ValuesConsumed, s.Timer.DrainedCount,
		strings.Join(parts, " "),
	)
	if s.SecondOpDone {
		summary += fmt.Sprintf(" | op1=%v op2=%v", s.StopResult, s.SecondOpResult)
	}
	if s.Timer.ThrowMsg != "" {
		summary += " | THROW=" + s.Timer.ThrowMsg
	}
	if s.Deadlocked {
		summary += " | DEADLOCK"
	}
	return summary
}

// Harness defines how a scenario initializes a fresh runtime Instance and maps
// abstract step codes onto scheduler thread steps.
type Harness struct {
	Revision string
	Scenario string
	Factory  rt.Factory

	// Optional bisimulation-sound state key override for symmetry-reduced multi-runner scenarios.
	CustomKey func(SimState) string

	// Optional action relabeler invoked after Apply(code) to include observed return values
	// in action labels (used by bounded linearizability history checks via tools/histories.py).
	LabelAfter func(prev SimState, rawAction string, next SimState) string

	// Setup builds a fresh Scheduler + Instance and registers threads.
	Build func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc)
}

// StepChoice is one enabled transition from the current replayed scheduler state.
type StepChoice struct {
	Code   int
	Action string
}

// StepFunc lists enabled StepChoices from the live scheduler/instance and executes a chosen code.
type StepFunc struct {
	Enabled func(sched *rtshim.Scheduler, inst rt.Instance) []StepChoice
	Apply   func(sched *rtshim.Scheduler, inst rt.Instance, code int) error
}

// FinalizeFunc populates scenario-specific summary fields on SimState after replay.
type FinalizeFunc func(sched *rtshim.Scheduler, inst rt.Instance, st *SimState)

func captureState(rev, scen string, steps []int, sched *rtshim.Scheduler, inst rt.Instance, finalize FinalizeFunc) SimState {
	snap := inst.Snapshot()
	threads := make([]ThreadState, len(sched.Threads))
	allDone := true
	anyReady := false
	anyBlocked := false
	for i, t := range sched.Threads {
		threads[i] = ThreadState{
			ID:         t.ID,
			Name:       t.Name,
			Status:     t.Status.String(),
			Point:      t.Point,
			HasBoolRes: t.HasBoolRes,
			BoolResult: t.BoolResult,
			RecvOK:     t.RecvOK,
			RecvVal:    uint64(t.RecvVal),
		}
		switch t.Status {
		case rtshim.ThreadDone:
		case rtshim.ThreadReady:
			allDone = false
			anyReady = true
		case rtshim.ThreadWaitingLock, rtshim.ThreadWaitingChan:
			allDone = false
			anyBlocked = true
		case rtshim.ThreadThrown:
			allDone = false
		default:
			allDone = false
		}
	}
	st := SimState{
		Revision:   rev,
		Scenario:   scen,
		Steps:      slices.Clone(steps),
		Now:        sched.Now,
		Threads:    threads,
		Timer:      snap,
		AllDone:    allDone && snap.ThrowMsg == "",
		Deadlocked: !allDone && !anyReady && anyBlocked && snap.ThrowMsg == "",
	}
	if finalize != nil {
		finalize(sched, inst, &st)
	}
	return st
}

// BuildModel constructs a deterministic replay-backed Stateright Model[SimState].
func (h Harness) BuildModel() sr.Model[SimState] {
	replayTo := func(steps []int) (SimState, []StepChoice, error) {
		sched, inst, sf, fin := h.Build(h.Factory)
		defer sched.Abort()
		for _, code := range steps {
			if err := sf.Apply(sched, inst, code); err != nil {
				return SimState{}, nil, err
			}
		}
		st := captureState(h.Revision, h.Scenario, steps, sched, inst, fin)
		choices := sf.Enabled(sched, inst)
		return st, choices, nil
	}

	initState, _, err := replayTo(nil)
	if err != nil {
		panic(fmt.Sprintf("failed to build initial state for %s/%s: %v", h.Revision, h.Scenario, err))
	}

	keyFn := func(s SimState) string { return s.CanonicalKey() }
	if h.CustomKey != nil {
		keyFn = h.CustomKey
	}

	return sr.Model[SimState]{
		Initial: []SimState{initState},
		Key:     keyFn,
		Next: func(s SimState) ([]sr.Transition[SimState], error) {
			if s.Timer.ThrowMsg != "" || s.AllDone || s.Deadlocked {
				return nil, nil
			}
			_, choices, err := replayTo(s.Steps)
			if err != nil {
				return nil, err
			}
			if len(choices) == 0 {
				return nil, nil
			}
			out := make([]sr.Transition[SimState], 0, len(choices))
			for _, ch := range choices {
				nextSteps := append(slices.Clone(s.Steps), ch.Code)
				nextState, _, err := replayTo(nextSteps)
				if err != nil {
					return nil, err
				}
				action := ch.Action
				if h.LabelAfter != nil {
					action = h.LabelAfter(s, action, nextState)
				}
				out = append(out, sr.Transition[SimState]{
					Action: action,
					To:     nextState,
				})
			}
			return out, nil
		},
	}
}

// Scenario pairs a Stateright Model with differential (both-engine) safety/LTL/AG-EF
// properties and native Stateright-TL v0.4 CTL* branching-time properties.
type Scenario struct {
	Name              string
	Description       string
	Revision          rt.RevisionMeta
	Model             sr.Model[SimState]
	Properties        []sr.Property[SimState] // Safety, LTL, and AlwaysReachable (AG EF) checked on `both`
	CTLStarProperties []sr.Property[SimState] // Nested CTL* (`sr.CTLStar`) checked on `stateright-tl` v0.4
	Limits            sr.Limits
	Mode              sr.Mode
}

// RunScenario executes sc on the requested Stateright backend, verifies every
// returned counterexample via Model.Replay, and optionally records SR_RECORD JSON.
// When ctlStarOnly is true, it runs sc.CTLStarProperties on sr.TL.
func RunScenario(ctx context.Context, sc Scenario, backend sr.Backend, recordPath string, ctlStarOnly bool) (*sr.Report[SimState], time.Duration, error) {
	if recordPath != "" {
		os.Setenv("SR_RECORD", recordPath)
		defer os.Unsetenv("SR_RECORD")
	}
	opts := sr.Options{
		Backend: backend,
		Mode:    sc.Mode,
		Limits:  sc.Limits,
	}
	if opts.Mode == "" {
		opts.Mode = sr.Terminal
	}
	props := sc.Properties
	if ctlStarOnly {
		opts.Backend = sr.TL
		props = sc.CTLStarProperties
	}
	start := time.Now()
	rep, err := sr.Check(ctx, sc.Model, opts, props...)
	elapsed := time.Since(start)
	if err != nil {
		return rep, elapsed, err
	}
	for _, r := range rep.Results {
		if r.Trace != nil {
			if rerr := sc.Model.Replay(rep.Mode, *r.Trace); rerr != nil {
				return rep, elapsed, fmt.Errorf("replay failed for %s/%s/%s: %w", sc.Revision.Name, sc.Name, r.Name, rerr)
			}
		}
	}
	return rep, elapsed, nil
}

// PrintReport logs scenario results and any counterexample traces.
func PrintReport(sc Scenario, rep *sr.Report[SimState], elapsed time.Duration) {
	stats := "incomplete"
	if rep.Complete != nil {
		stats = fmt.Sprintf("%d states, %d edges, depth %d", rep.Complete.States, rep.Complete.Edges, rep.Complete.Depth)
	}
	fmt.Printf("\n=== [%s] %s (%s, %s, %v) ===\n", sc.Revision.Name, sc.Name, rep.Backend, stats, elapsed.Round(time.Millisecond))
	for _, r := range rep.Results {
		reason := ""
		if r.Reason != "" {
			reason = " (" + r.Reason + ")"
		}
		fmt.Printf("  %-36s => %s%s\n", r.Name, r.Verdict, reason)
		if r.Verdict == sr.Violated && r.Trace != nil {
			PrintTrace(*r.Trace)
		}
	}
}

// PrintTrace prints a replayable Stateright counterexample trace.
func PrintTrace(t sr.Trace[SimState]) {
	fmt.Printf("    START: %s\n", t.Start.ShortSummary())
	for i, h := range t.Prefix {
		act := h.Action
		if h.Slot == -1 {
			act = "<stutter>"
		}
		fmt.Printf("    [%02d] %-34s -> %s\n", i+1, act, h.To.ShortSummary())
	}
	if len(t.Cycle) > 0 {
		fmt.Printf("    --- CYCLE (%d hops) ---\n", len(t.Cycle))
		for i, h := range t.Cycle {
			act := h.Action
			if h.Slot == -1 {
				act = "<stutter>"
			}
			fmt.Printf("    [C%02d] %-33s -> %s\n", i+1, act, h.To.ShortSummary())
		}
	}
	last := t.Start
	if len(t.Prefix) > 0 {
		last = t.Prefix[len(t.Prefix)-1].To
	}
	if len(t.Cycle) > 0 {
		last = t.Cycle[len(t.Cycle)-1].To
	}
	if last.Diagnostic != "" {
		fmt.Printf("    DIAG: %s\n", last.Diagnostic)
	}
}
