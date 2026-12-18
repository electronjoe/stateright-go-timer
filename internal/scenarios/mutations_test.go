package scenarios

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	sr "github.com/ANRGUSC/stateright-frontends/go"
	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl611496"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl617497"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl620136"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl621616"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl811520"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl811520cas"
	"github.com/electronjoe/stateright-go-timer/internal/rt/go1230"
	"github.com/electronjoe/stateright-go-timer/internal/rtshim"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func ensureEnginePath(t *testing.T) {
	t.Helper()
	binDir := filepath.Join(repoRoot(t), "tools", "bin")
	if _, err := os.Stat(filepath.Join(binDir, "stateright-both")); err == nil {
		orig := os.Getenv("PATH")
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+orig)
	}
}

// TestNoGoroutineLeaks verifies that Abort() cleanly unwinds and joins every
// cooperatively scheduled goroutine across hundreds of Stateright replays.
func TestNoGoroutineLeaks(t *testing.T) {
	ensureEnginePath(t)
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, sc := range []Scenario{
		StopRace69312(go1230.Factory),
		StopRace69312(cl621616.Factory),
		SeqStopStop80760(cl621616.Factory),
		TimerResetConcurrent69969(cl620136.Factory),
		TimerResetConcurrent69969(cl621616.Factory),
	} {
		if _, _, err := RunScenario(ctx, sc, sr.Both, "", false); err != nil {
			t.Fatalf("RunScenario(%s/%s): %v", sc.Revision.Name, sc.Name, err)
		}
	}

	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("goroutine leak detected: before=%d after=%d", before, after)
	}
}

// TestFiveRevisionHistoricalMatrix verifies the exact bug/fix progression across
// all 5 verbatim upstream Go runtime/time.go commits on:
//   - Differential `stateright-both` (including differential CTL AG EF `AlwaysReachable`!)
//   - Native Stateright-TL v0.4 `sr.CTLStar` nested branching-time properties.
//
// Includes all 4 distinct upstream issues: #69312, #69880, #69969, and open Go 1.24–1.27 #80760.
func TestFiveRevisionHistoricalMatrix(t *testing.T) {
	ensureEnginePath(t)

	type expectation struct {
		rev           rt.Factory
		scenario      func(rt.Factory) Scenario
		expectPass    bool
		expectFailP   string
		expectCTLPass bool
		expectCTLFail string
	}

	cases := []expectation{
		// go1.23.0: violates #69312 across Stop (lazy, heap, select-unblock), Reset, and 2-op sequential cases.
		{go1230.Factory, StopRace69312, false, "AlwaysCanComplete", false, "CTLStar_StopFalseGuaranteesDelivery"},
		{go1230.Factory, StopRaceHeap69312, false, "AlwaysCanComplete", false, "CTLStar_StopFalseGuaranteesDelivery"},
		{go1230.Factory, ResetRace69312, false, "ResetReturnsTrueWhenUnread", true, ""},
		{go1230.Factory, SelectUnblockHeapRace, false, "AlwaysCanComplete", false, "CTLStar_StopFalseGuaranteesDelivery"},
		{go1230.Factory, TickerConcurrent69880, true, "", true, ""},
		{go1230.Factory, TimerResetConcurrent69969, true, "", true, ""},
		{go1230.Factory, SeqStopStop80760, false, "ExactSingleStopClaim", true, ""},
		{go1230.Factory, SeqStopReset80760, false, "NoLostOrDoubleClaim", true, ""},

		// CL 611496: fixes #69312, introduces #69880 (Ticker), #69969 (Timer), AND #80760 (sequential double-claim).
		{cl611496.Factory, StopRace69312, true, "", true, ""},
		{cl611496.Factory, StopRaceHeap69312, true, "", true, ""},
		{cl611496.Factory, ResetRace69312, true, "", true, ""},
		{cl611496.Factory, SelectUnblockHeapRace, true, "", true, ""},
		{cl611496.Factory, TickerConcurrent69880, false, "NoRuntimeThrow", false, "CTLStar_IsSendingAlwaysDrainable"},
		{cl611496.Factory, TimerResetConcurrent69969, false, "NoRuntimeThrow", false, "CTLStar_IsSendingAlwaysDrainable"},
		{cl611496.Factory, SeqStopStop80760, false, "SecondStopMustReturnFalse", true, ""},
		{cl611496.Factory, SeqStopReset80760, false, "ResetAfterStopMustReturnFalse", true, ""},

		// CL 617497: clears isSending earlier, still hits #69880, #69969, and #80760.
		{cl617497.Factory, StopRace69312, true, "", true, ""},
		{cl617497.Factory, ResetRace69312, true, "", true, ""},
		{cl617497.Factory, TickerConcurrent69880, false, "NoRuntimeThrow", false, "CTLStar_IsSendingAlwaysDrainable"},
		{cl617497.Factory, TimerResetConcurrent69969, false, "NoRuntimeThrow", false, "CTLStar_IsSendingAlwaysDrainable"},
		{cl617497.Factory, SeqStopStop80760, false, "SecondStopMustReturnFalse", true, ""},
		{cl617497.Factory, SeqStopReset80760, false, "ResetAfterStopMustReturnFalse", true, ""},

		// CL 620136: skips tickers (fixes #69880), still hits #69969 and #80760.
		{cl620136.Factory, StopRace69312, true, "", true, ""},
		{cl620136.Factory, ResetRace69312, true, "", true, ""},
		{cl620136.Factory, TickerConcurrent69880, true, "", true, ""},
		{cl620136.Factory, TimerResetConcurrent69969, false, "NoRuntimeThrow", false, "CTLStar_IsSendingAlwaysDrainable"},
		{cl620136.Factory, SeqStopStop80760, false, "SecondStopMustReturnFalse", true, ""},
		{cl620136.Factory, SeqStopReset80760, false, "ResetAfterStopMustReturnFalse", true, ""},

		// CL 621616: fixes #69312, #69880, #69969 — YET STILL VIOLATES OPEN GO 1.24–1.27 BUG #80760!
		{cl621616.Factory, StopRace69312, true, "", true, ""},
		{cl621616.Factory, StopRaceHeap69312, true, "", true, ""},
		{cl621616.Factory, ResetRace69312, true, "", true, ""},
		{cl621616.Factory, SelectUnblockHeapRace, true, "", true, ""},
		{cl621616.Factory, TickerConcurrent69880, true, "", true, ""},
		{cl621616.Factory, TimerResetConcurrent69969, true, "", true, ""},
		{cl621616.Factory, SeqStopStop80760, false, "SecondStopMustReturnFalse", true, ""},
		{cl621616.Factory, SeqStopReset80760, false, "ResetAfterStopMustReturnFalse", true, ""},

		// Pending Gerrit CL 811520 (PR #80762): fixes 1-firing #80760, YET FAILS 2-firing post-recv Stop()/Reset()!
		{cl811520.Factory, StopRace69312, true, "", true, ""},
		{cl811520.Factory, ResetRace69312, true, "", true, ""},
		{cl811520.Factory, SeqStopStop80760, true, "", true, ""},
		{cl811520.Factory, SeqStopReset80760, true, "", true, ""},
		{cl811520.Factory, CL811520MultiFireStopAfterRecv, false, "StopAfterRecvMustReturnFalse", true, ""},
		{cl811520.Factory, CL811520MultiFireResetAfterRecv, false, "ResetAfterRecvMustReturnFalse", true, ""},

		// Proposed CL 811520 + CAS fix (atomic.Uintptr sendSeq cleared on commit): 100% GREEN across all bugs!
		{cl811520cas.Factory, StopRace69312, true, "", true, ""},
		{cl811520cas.Factory, StopRaceHeap69312, true, "", true, ""},
		{cl811520cas.Factory, ResetRace69312, true, "", true, ""},
		{cl811520cas.Factory, SelectUnblockHeapRace, true, "", true, ""},
		{cl811520cas.Factory, TickerConcurrent69880, true, "", true, ""},
		{cl811520cas.Factory, TimerResetConcurrent69969, true, "", true, ""},
		{cl811520cas.Factory, SeqStopStop80760, true, "", true, ""},
		{cl811520cas.Factory, SeqStopReset80760, true, "", true, ""},
		{cl811520cas.Factory, CL811520MultiFireStopAfterRecv, true, "", true, ""},
		{cl811520cas.Factory, CL811520MultiFireResetAfterRecv, true, "", true, ""},
	}

	for _, tc := range cases {
		sc := tc.scenario(tc.rev)
		t.Run(tc.rev.Meta.Name+"/"+sc.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			// 1. Differential `stateright-both` (invariants + LTL + differential CTL AG EF).
			rep, _, err := RunScenario(ctx, sc, sr.Both, "", false)
			if err != nil {
				t.Fatalf("both RunScenario failed: %v", err)
			}
			if rep.Complete == nil {
				t.Fatalf("expected complete graph, got incomplete")
			}
			checkVerdicts(t, "both", rep.Results, tc.expectPass, tc.expectFailP)

			// 2. Native Stateright-TL v0.4 `sr.CTLStar` branching-time properties.
			if len(sc.CTLStarProperties) > 0 {
				ctlRep, _, err := RunScenario(ctx, sc, sr.TL, "", true)
				if err != nil {
					t.Fatalf("CTL* RunScenario failed: %v", err)
				}
				if ctlRep.Complete == nil {
					t.Fatalf("expected complete CTL* graph")
				}
				checkVerdicts(t, "ctlstar", ctlRep.Results, tc.expectCTLPass, tc.expectCTLFail)
			}
		})
	}
}

func checkVerdicts(t *testing.T, label string, results []sr.Result[SimState], expectPass bool, expectFailP string) {
	t.Helper()
	var violated []string
	for _, r := range results {
		if r.Verdict == sr.Inconclusive {
			t.Fatalf("%s: unexpected Inconclusive on %s: %s", label, r.Name, r.Reason)
		}
		if r.Verdict == sr.Violated {
			violated = append(violated, r.Name)
		}
	}
	if expectPass && len(violated) > 0 {
		t.Fatalf("%s: expected PASS, got violations: %v", label, violated)
	}
	if !expectPass {
		found := false
		for _, v := range violated {
			if v == expectFailP {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: expected violation of %q, got %v", label, expectFailP, violated)
		}
	}
}

// TestSymmetryReductionBisimulationAudit audits the CustomKey symmetry reduction
// used in ticker_concurrent_69880 and timer_reset_concurrent_69969 at K=4 runners
// by comparing the symmetry-reduced graph directly against the unreduced exact-schedule
// graph on both `both` and `CTL*`, asserting identical property verdicts and reachability.
func TestSymmetryReductionBisimulationAudit(t *testing.T) {
	ensureEnginePath(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, pair := range []struct {
		name string
		red  Scenario
		full Scenario
	}{
		{
			name: "ticker_k4_cl621616",
			red:  tickerConcurrentParam(cl621616.Factory, 4, true),
			full: tickerConcurrentParam(cl621616.Factory, 4, false),
		},
		{
			name: "timer_reset_k4_cl621616",
			red:  timerResetConcurrentParam(cl621616.Factory, 4, true),
			full: timerResetConcurrentParam(cl621616.Factory, 4, false),
		},
	} {
		t.Run(pair.name, func(t *testing.T) {
			repRed, _, err := RunScenario(ctx, pair.red, sr.Both, "", false)
			if err != nil {
				t.Fatalf("reduced both: %v", err)
			}
			repFull, _, err := RunScenario(ctx, pair.full, sr.Both, "", false)
			if err != nil {
				t.Fatalf("unreduced both: %v", err)
			}
			if repRed.Complete == nil || repFull.Complete == nil {
				t.Fatalf("incomplete audit graph")
			}
			if repRed.Complete.States >= repFull.Complete.States {
				t.Fatalf("expected symmetry reduction to shrink graph: reduced=%d full=%d",
					repRed.Complete.States, repFull.Complete.States)
			}
			for i := range repRed.Results {
				if repRed.Results[i].Verdict != repFull.Results[i].Verdict {
					t.Fatalf("symmetry verdict mismatch on %s: reduced=%s full=%s",
						repRed.Results[i].Name, repRed.Results[i].Verdict, repFull.Results[i].Verdict)
				}
			}

			ctlRed, _, err := RunScenario(ctx, pair.red, sr.TL, "", true)
			if err != nil {
				t.Fatalf("reduced CTL*: %v", err)
			}
			ctlFull, _, err := RunScenario(ctx, pair.full, sr.TL, "", true)
			if err != nil {
				t.Fatalf("unreduced CTL*: %v", err)
			}
			for i := range ctlRed.Results {
				if ctlRed.Results[i].Verdict != ctlFull.Results[i].Verdict {
					t.Fatalf("symmetry CTL* mismatch on %s: reduced=%s full=%s",
						ctlRed.Results[i].Name, ctlRed.Results[i].Verdict, ctlFull.Results[i].Verdict)
				}
			}
			t.Logf("%s bisimulation audited: reduced=%d states vs unreduced=%d states (100%% verdict agreement)",
				pair.name, repRed.Complete.States, repFull.Complete.States)
		})
	}
}

// TestBoundedHistoryLinearizabilityOracle exercises Bhaskar's new bounded client
// history oracle (`tools/histories.py` + `stateright-history`) from stateright-frontends@1e12dfcf3b:
//   - Records `cl621616/seq_stop_stop_80760` as an `sr-evidence/1` file
//   - Projects `stop1` as linearizable `write(0)` (initial=1) and sequential `stop2` as `read()`
//   - Verifies `stateright-history` independently flags the #80760 stale-read violation
//     (`stop2` reads `1` strictly after `stop1`'s `write(0)` returned!).
func TestBoundedHistoryLinearizabilityOracle(t *testing.T) {
	ensureEnginePath(t)
	root := repoRoot(t)
	histBin := filepath.Join(root, "tools", "bin", "stateright-history")
	if _, err := os.Stat(histBin); err != nil {
		t.Fatalf("stateright-history binary missing at %s: %v", histBin, err)
	}

	tmpDir := t.TempDir()
	recPath := filepath.Join(tmpDir, "cl621616__seq_stop_stop_80760.json")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	sc := SeqStopStop80760(cl621616.Factory)
	if _, _, err := RunScenario(ctx, sc, sr.Both, recPath, false); err != nil {
		t.Fatalf("RunScenario: %v", err)
	}

	cmd := exec.CommandContext(
		ctx,
		"python3",
		filepath.Join(root, "tools", "histories.py"),
		recPath,
		filepath.Join(root, "tools", "seq_stop_stop_events.json"),
		"--max-paths", "2000",
		"--check", histBin,
	)
	out, err := cmd.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 1 {
		t.Fatalf("expected stateright-history exit code 1 (linearizability violation for #80760), got err=%v\noutput:\n%s", err, string(out))
	}
	text := string(out)
	if !strings.Contains(text, `"violated"`) && !strings.Contains(text, `"Violated"`) && !strings.Contains(text, `"ok": false`) && !strings.Contains(text, `"ok":false`) {
		t.Fatalf("expected linearizability violation report in stateright-history output, got:\n%s", text)
	}

	// Positive control: proposed cl811520cas fix MUST pass stateright-history with exit code 0 (0/233 violations).
	fixRecPath := filepath.Join(tmpDir, "cl811520cas__seq_stop_stop_80760.json")
	fixSc := SeqStopStop80760(cl811520cas.Factory)
	if _, _, err := RunScenario(ctx, fixSc, sr.Both, fixRecPath, false); err != nil {
		t.Fatalf("RunScenario(cl811520cas): %v", err)
	}
	fixCmd := exec.CommandContext(
		ctx,
		"python3",
		filepath.Join(root, "tools", "histories.py"),
		fixRecPath,
		filepath.Join(root, "tools", "seq_stop_stop_events.json"),
		"--max-paths", "2000",
		"--check", histBin,
	)
	if fixOut, err := fixCmd.CombinedOutput(); err != nil {
		t.Fatalf("expected stateright-history exit 0 on cl811520cas, got err=%v\noutput:\n%s", err, string(fixOut))
	}
}

// TestNegativeControlMutations proves our invariants, differential AG EF, and
// native CTL* properties are not vacuously true on cl621616 by injecting faults.
func TestNegativeControlMutations(t *testing.T) {
	ensureEnginePath(t)

	// Mutation 1: Force false-negative Stop() on cl621616 -> caught by Invariant, differential AG EF, AND CTL*.
	t.Run("mutated_false_negative_stop_caught_by_both_and_ctlstar", func(t *testing.T) {
		h := Harness{
			Revision: "cl621616_mut_false_stop",
			Scenario: "mut_stop",
			Factory:  cl621616.Factory,
			Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
				sched := rtshim.NewScheduler(100)
				inst := f.New(sched)
				sched.SetSetupContext()
				inst.CreateChanTimer(100, 0)
				sched.ClearSetupContext()

				var stopper *rtshim.Thread
				sched.AddThread("runner", func() { inst.MaybeRunChan() })
				stopper = sched.AddThread("stopper", func() {
					_ = inst.Stop()
					stopper.BoolResult = false // MUTATION
					stopper.HasBoolRes = true
					inst.ChanRecv(true)
				})
				fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
					if stopper.HasBoolRes {
						st.StopDone = true
						st.StopResult = stopper.BoolResult
					}
				}
				return sched, inst, defaultThreadStepFunc(), fin
			},
		}
		sc := Scenario{
			Name:     "mut_stop",
			Revision: cl621616.Meta,
			Model:    h.BuildModel(),
			Limits:   sr.Limits{States: 10000, Edges: 50000},
			Properties: []sr.Property[SimState]{
				sr.Invariant("NoDeadlockOnStopDrain", func(s SimState) bool { return !s.Deadlocked }),
				sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool { return s.AllDone }),
			},
			CTLStarProperties: []sr.Property[SimState]{
				ctlStarCanAlwaysComplete(),
				ctlStarStopFalseDelivers(),
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		rep, _, err := RunScenario(ctx, sc, sr.Both, "", false)
		if err != nil {
			t.Fatalf("both RunScenario: %v", err)
		}
		for _, r := range rep.Results {
			if r.Verdict != sr.Violated {
				t.Fatalf("negative-control mutation %s was NOT caught on both (verdict=%s)", r.Name, r.Verdict)
			}
		}

		ctlRep, _, err := RunScenario(ctx, sc, sr.TL, "", true)
		if err != nil {
			t.Fatalf("CTL* RunScenario: %v", err)
		}
		for _, r := range ctlRep.Results {
			if r.Verdict != sr.Violated {
				t.Fatalf("negative-control mutation %s was NOT caught by CTL* (verdict=%s)", r.Name, r.Verdict)
			}
		}
	})

	// Mutation 2: Revert to pre-Go 1.23 GODEBUG=asynctimerchan=1 -> caught by NoStaleValueAfterReset AND CTL*.
	t.Run("mutated_asynctimerchan_1_caught_by_both_and_ctlstar", func(t *testing.T) {
		h := Harness{
			Revision: "cl621616_mut_async",
			Scenario: "mut_async_reset",
			Factory:  cl621616.Factory,
			Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
				sched := rtshim.NewScheduler(100)
				sched.AsyncTimerChan = true // MUTATION
				inst := f.New(sched)
				sched.SetSetupContext()
				inst.CreateChanTimer(100, 0)
				sched.ClearSetupContext()

				var resetter *rtshim.Thread
				sched.AddThread("runner", func() { inst.MaybeRunChan() })
				resetter = sched.AddThread("resetter", func() {
					resetter.BoolResult = inst.Reset(500, 0)
					resetter.HasBoolRes = true
				})
				fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
					if resetter.HasBoolRes {
						st.ResetDone = true
						st.ResetResult = resetter.BoolResult
					}
				}
				return sched, inst, defaultThreadStepFunc(), fin
			},
		}
		sc := Scenario{
			Name:     "mut_async_reset",
			Revision: cl621616.Meta,
			Model:    h.BuildModel(),
			Limits:   sr.Limits{States: 10000, Edges: 50000},
			Properties: []sr.Property[SimState]{
				sr.Invariant("NoStaleValueAfterReset", func(s SimState) bool {
					if !s.AllDone {
						return true
					}
					return s.Timer.ChanQCount == 0
				}),
			},
			CTLStarProperties: []sr.Property[SimState]{
				ctlStarResetNoStaleEver(),
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		rep, _, err := RunScenario(ctx, sc, sr.Both, "", false)
		if err != nil {
			t.Fatalf("both RunScenario: %v", err)
		}
		if len(rep.Results) == 0 || rep.Results[0].Verdict != sr.Violated {
			t.Fatalf("expected async mutation to violate NoStaleValueAfterReset, got %+v", rep.Results)
		}

		ctlRep, _, err := RunScenario(ctx, sc, sr.TL, "", true)
		if err != nil {
			t.Fatalf("CTL* RunScenario: %v", err)
		}
		if len(ctlRep.Results) == 0 || ctlRep.Results[0].Verdict != sr.Violated {
			t.Fatalf("expected async mutation to violate CTLStar_NoStaleEverAfterReset, got %+v", ctlRep.Results)
		}
	})
}
