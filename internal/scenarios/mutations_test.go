package scenarios

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	sr "github.com/ANRGUSC/stateright-frontends/go"
	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl611496"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl617497"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl620136"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl621616"
	"github.com/electronjoe/stateright-go-timer/internal/rt/go1230"
	"github.com/electronjoe/stateright-go-timer/internal/rtshim"
)

func ensureEnginePath(t *testing.T) {
	t.Helper()
	// Make sure repo-local tools/bin is on PATH when running `go test`.
	wd, err := os.Getwd()
	if err != nil {
		return
	}
	binDir := filepath.Clean(filepath.Join(wd, "..", "..", "tools", "bin"))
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
		TimerResetConcurrent69969(cl620136.Factory),
		TimerResetConcurrent69969(cl621616.Factory),
	} {
		if _, _, err := RunScenario(ctx, sc, sr.Both, ""); err != nil {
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

// TestFiveRevisionHistoricalMatrix programmatically verifies the exact
// historical bug/fix progression across all 5 verbatim upstream Go runtime/time.go
// commits on both differential (`stateright-both`) and CTL `AG EF` (`stateright-upstream`).
func TestFiveRevisionHistoricalMatrix(t *testing.T) {
	ensureEnginePath(t)

	type expectation struct {
		rev         rt.Factory
		scenario    func(rt.Factory) Scenario
		expectPass  bool
		expectFailP string // expected violated property name when expectPass == false
	}

	cases := []expectation{
		// go1.23.0: violates #69312 on Stop (lazy & heap) and Reset; no uint8 isSending throw yet.
		{go1230.Factory, StopRace69312, false, "NoDeadlockOnStopDrain"},
		{go1230.Factory, StopRaceHeap69312, false, "NoDeadlockOnStopDrain"},
		{go1230.Factory, ResetRace69312, false, "ResetReturnsTrueWhenUnread"},
		{go1230.Factory, TickerConcurrent69880, true, ""},
		{go1230.Factory, TimerResetConcurrent69969, true, ""},

		// CL 611496: fixes #69312, introduces #69880 (Ticker) and #69969 (Timer) uint8 overflow crash.
		{cl611496.Factory, StopRace69312, true, ""},
		{cl611496.Factory, StopRaceHeap69312, true, ""},
		{cl611496.Factory, ResetRace69312, true, ""},
		{cl611496.Factory, TickerConcurrent69880, false, "NoRuntimeThrow"},
		{cl611496.Factory, TimerResetConcurrent69969, false, "NoRuntimeThrow"},

		// CL 617497: clears isSending earlier, still crashes on #69880 and #69969.
		{cl617497.Factory, StopRace69312, true, ""},
		{cl617497.Factory, ResetRace69312, true, ""},
		{cl617497.Factory, TickerConcurrent69880, false, "NoRuntimeThrow"},
		{cl617497.Factory, TimerResetConcurrent69969, false, "NoRuntimeThrow"},

		// CL 620136: skips isSending for tickers (fixes #69880), still crashes on #69969 for Timers.
		{cl620136.Factory, StopRace69312, true, ""},
		{cl620136.Factory, ResetRace69312, true, ""},
		{cl620136.Factory, TickerConcurrent69880, true, ""},
		{cl620136.Factory, TimerResetConcurrent69969, false, "NoRuntimeThrow"},

		// CL 621616: atomic.Int32 counter — ALL scenarios 100% Verified!
		{cl621616.Factory, StopRace69312, true, ""},
		{cl621616.Factory, StopRaceHeap69312, true, ""},
		{cl621616.Factory, ResetRace69312, true, ""},
		{cl621616.Factory, TickerConcurrent69880, true, ""},
		{cl621616.Factory, TimerResetConcurrent69969, true, ""},
	}

	for _, tc := range cases {
		sc := tc.scenario(tc.rev)
		t.Run(tc.rev.Meta.Name+"/"+sc.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			rep, _, err := RunScenario(ctx, sc, sr.Both, "")
			if err != nil {
				t.Fatalf("RunScenario failed: %v", err)
			}
			if rep.Complete == nil {
				t.Fatalf("expected complete graph, got incomplete")
			}

			var violated []string
			for _, r := range rep.Results {
				if r.Verdict == sr.Inconclusive {
					t.Fatalf("unexpected Inconclusive on %s: %s", r.Name, r.Reason)
				}
				if r.Verdict == sr.Violated {
					violated = append(violated, r.Name)
				}
			}

			if tc.expectPass && len(violated) > 0 {
				t.Fatalf("expected PASS, got violations: %v", violated)
			}
			if !tc.expectPass {
				found := false
				for _, v := range violated {
					if v == tc.expectFailP {
						found = true
					}
				}
				if !found {
					t.Fatalf("expected violation of %q, got %v", tc.expectFailP, violated)
				}
			}

			// Also verify CTL AG EF recoverability on upstream backend when defined.
			if len(sc.CTLProperties) > 0 {
				ctlRep, _, err := RunScenario(ctx, sc, sr.Upstream, "")
				if err != nil {
					t.Fatalf("CTL RunScenario failed: %v", err)
				}
				for _, r := range ctlRep.Results {
					if r.Name == "AlwaysCanComplete" {
						if tc.expectPass && r.Verdict != sr.Verified {
							t.Fatalf("expected CTL AG EF AlwaysCanComplete Verified, got %s", r.Verdict)
						}
						if !tc.expectPass && r.Verdict != sr.Violated {
							t.Fatalf("expected CTL AG EF AlwaysCanComplete Violated (trap), got %s", r.Verdict)
						}
					}
				}
			}
		})
	}
}

// TestNegativeControlMutations proves that our Stateright properties are not
// vacuously true on cl621616 by injecting deliberate faults into cl621616 harnesses
// and asserting that Stateright immediately detects each injected violation.
func TestNegativeControlMutations(t *testing.T) {
	ensureEnginePath(t)

	// Mutation 1: Simulate a broken caller/Stop contract where Stop() returns false
	// even when cl621616 actually stopped the timer (injecting a false-negative Stop result).
	t.Run("mutated_false_negative_stop_caught_by_deadlock_and_ctl", func(t *testing.T) {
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
					// MUTATION: Force false return even though timer was stopped!
					stopper.BoolResult = false
					stopper.HasBoolRes = true
					inst.ChanRecv(true)
				})
				return sched, inst, defaultThreadStepFunc(), nil
			},
		}
		sc := Scenario{
			Name:     "mut_stop",
			Revision: cl621616.Meta,
			Model:    h.BuildModel(),
			Limits:   sr.Limits{States: 10000, Edges: 50000},
			Properties: []sr.Property[SimState]{
				sr.Invariant("NoDeadlockOnStopDrain", func(s SimState) bool { return !s.Deadlocked }),
			},
			CTLProperties: []sr.Property[SimState]{
				sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool { return s.AllDone }),
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rep, _, err := RunScenario(ctx, sc, sr.Upstream, "")
		if err != nil {
			t.Fatalf("RunScenario: %v", err)
		}
		for _, r := range rep.Results {
			if r.Verdict != sr.Violated {
				t.Fatalf("negative-control mutation %s was NOT caught (verdict=%s)", r.Name, r.Verdict)
			}
		}
	})

	// Mutation 2: Simulate GODEBUG=asynctimerchan=1 (pre-Go 1.23 async buffered mode)
	// under ResetRace69312 to verify our NoStaleValueAfterReset invariant catches stale
	// unread values left in the channel when Go 1.23's synchronous drain is disabled.
	t.Run("mutated_asynctimerchan_1_caught_by_no_stale_value_after_reset", func(t *testing.T) {
		h := Harness{
			Revision: "cl621616_mut_async",
			Scenario: "mut_async_reset",
			Factory:  cl621616.Factory,
			Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
				sched := rtshim.NewScheduler(100)
				sched.AsyncTimerChan = true // MUTATION: revert to pre-1.23 async timer channels!
				inst := f.New(sched)
				sched.SetSetupContext()
				inst.CreateChanTimer(100, 0)
				sched.ClearSetupContext()

				sched.AddThread("runner", func() { inst.MaybeRunChan() })
				sched.AddThread("resetter", func() { inst.Reset(500, 0) })
				return sched, inst, defaultThreadStepFunc(), nil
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
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rep, _, err := RunScenario(ctx, sc, sr.Both, "")
		if err != nil {
			t.Fatalf("RunScenario: %v", err)
		}
		if len(rep.Results) == 0 || rep.Results[0].Verdict != sr.Violated {
			t.Fatalf("expected async mutation to violate NoStaleValueAfterReset, got %+v", rep.Results)
		}
	})
}
