package scenarios

import (
	"fmt"

	sr "github.com/ANRGUSC/stateright-frontends/go"
	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rtshim"
)

// defaultThreadStepFunc exposes one enabled transition per currently runnable
// cooperative thread, labeled with `<threadName>:<currentYieldPoint>`.
func defaultThreadStepFunc() StepFunc {
	return StepFunc{
		Enabled: func(sched *rtshim.Scheduler, _ rt.Instance) []StepChoice {
			ids := sched.RunnableIDs()
			out := make([]StepChoice, 0, len(ids))
			for _, id := range ids {
				t := sched.Threads[id]
				out = append(out, StepChoice{
					Code:   id,
					Action: fmt.Sprintf("%s:%s", t.Name, t.Point),
				})
			}
			return out
		},
		Apply: func(sched *rtshim.Scheduler, _ rt.Instance, code int) error {
			return sched.Step(code)
		},
	}
}

// AllForRevision constructs all 6 verification scenarios for a given upstream
// runtime/time.go revision.
func AllForRevision(f rt.Factory) []Scenario {
	return []Scenario{
		StopRace69312(f),
		StopRaceHeap69312(f),
		ResetRace69312(f),
		StopRecvRace3Way(f),
		TickerConcurrent69880(f),
		TimerResetConcurrent69969(f),
	}
}

// StopRace69312 models the core golang/go#69312 race on the lazy channel path:
//   - Runner calls t.maybeRunChan() at now >= t.when (entering unlockAndRun)
//   - Stopper executes Go's classic idiom: if !t.Stop() { <-t.C }
//
// In go1.23.0, if Stop() acquires sendLock+t.mu between unlockAndRun's t.unlock()
// and lock(&t.sendLock), Stop() returns false while cancelling the send via seq++,
// causing Stopper's `<-t.C` to deadlock permanently.
func StopRace69312(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "stop_race_69312",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0) // one-shot timer already due at now=100
			sched.ClearSetupContext()

			var stopper *rtshim.Thread
			runner := sched.AddThread("runner", func() {
				inst.MaybeRunChan()
			})
			stopper = sched.AddThread("stopper", func() {
				stopped := inst.Stop()
				stopper.BoolResult = stopped
				stopper.HasBoolRes = true
				if !stopped {
					// Idiomatic drain: if Stop() returned false, a value MUST be readable from t.C.
					inst.ChanRecv(true)
				}
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if runner.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				if stopper.HasBoolRes {
					st.StopDone = true
					st.StopResult = stopper.BoolResult
				}
				if st.Deadlocked {
					st.Diagnostic = "DEADLOCK (#69312): Stop() returned false after cancelling unlockAndRun via seq++, leaving <-t.C permanently blocked with 0 values delivered"
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "stop_race_69312",
		Description: "Core #69312 race: maybeRunChan/unlockAndRun vs idiomatic `if !t.Stop() { <-t.C }`",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 50000, Edges: 200000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("NoDeadlockOnStopDrain", func(s SimState) bool {
				return !s.Deadlocked
			}),
			sr.Invariant("TokenConservationOnComplete", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				stopClaimed := 0
				if s.StopResult {
					stopClaimed = 1
				}
				total := stopClaimed + s.Timer.ValuesConsumed + int(s.Timer.ChanQCount)
				return total == 1 && s.Timer.IsSending == 0
			}),
			sr.LTL("BothThreadsComplete", sr.Atom("AllDone", func(s SimState) bool {
				return s.AllDone
			}).Eventually()),
		},
		CTLProperties: []sr.Property[SimState]{
			sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool {
				return s.AllDone
			}),
		},
	}
}

// StopRaceHeap69312 models golang/go#69312 on the P-heap path:
// the timer is seated in P's 4-ary heap (as happens during a racing `select`),
// then P's timers.check(now) -> timers.run(now) -> unlockAndRun(now) races with
// `if !t.Stop() { <-t.C }`.
func StopRaceHeap69312(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "stop_race_heap_69312",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			// Place timer in P's heap (simulating a select that briefly watched t.C
			// and then unblocked, or a concurrent P checking the heap).
			inst.SeedTimerIntoHeap()
			sched.ClearSetupContext()

			var stopper *rtshim.Thread
			runner := sched.AddThread("p_check", func() {
				inst.CheckTimers(100)
			})
			stopper = sched.AddThread("stopper", func() {
				stopped := inst.Stop()
				stopper.BoolResult = stopped
				stopper.HasBoolRes = true
				if !stopped {
					inst.ChanRecv(true)
				}
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if runner.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				if stopper.HasBoolRes {
					st.StopDone = true
					st.StopResult = stopper.BoolResult
				}
				if st.Deadlocked {
					st.Diagnostic = "DEADLOCK (#69312 heap path): timers.check->unlockAndRun raced with Stop(); Stop() returned false and <-t.C blocked forever"
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "stop_race_heap_69312",
		Description: "Heap-path #69312 race: timers.check->timers.run->unlockAndRun vs `if !t.Stop() { <-t.C }`",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 50000, Edges: 200000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("NoDeadlockOnStopDrain", func(s SimState) bool {
				return !s.Deadlocked
			}),
			sr.Invariant("TokenConservationOnComplete", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				stopClaimed := 0
				if s.StopResult {
					stopClaimed = 1
				}
				total := stopClaimed + s.Timer.ValuesConsumed + int(s.Timer.ChanQCount)
				return total == 1 && s.Timer.IsSending == 0
			}),
			sr.LTL("BothThreadsComplete", sr.Atom("AllDone", func(s SimState) bool {
				return s.AllDone
			}).Eventually()),
		},
		CTLProperties: []sr.Property[SimState]{
			sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool {
				return s.AllDone
			}),
		},
	}
}

// ResetRace69312 models golang/go#69312 for Timer.Reset:
//   - Runner fires generation-1 via maybeRunChan()/unlockAndRun() at now=100
//   - Resetter calls t.Reset(500) concurrently (no receiver ever reads t.C)
//
// Because nobody read from t.C, Reset() MUST return true (the gen-1 firing was
// either prevented or drained), AND t.C MUST be empty once both finish (no stale
// gen-1 value left in the channel for the new gen-2 timer).
func ResetRace69312(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "reset_race_69312",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			sched.ClearSetupContext()

			var resetter *rtshim.Thread
			runner := sched.AddThread("runner", func() {
				inst.MaybeRunChan()
			})
			resetter = sched.AddThread("resetter", func() {
				wasActive := inst.Reset(500, 0)
				resetter.BoolResult = wasActive
				resetter.HasBoolRes = true
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if runner.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				if resetter.HasBoolRes {
					st.ResetDone = true
					st.ResetResult = resetter.BoolResult
				}
				if st.AllDone && !st.ResetResult && st.Timer.ValuesConsumed == 0 {
					st.Diagnostic = "VIOLATION (#69312 Reset): Reset() returned false even though gen-1 was cancelled and 0 values were read from t.C"
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "reset_race_69312",
		Description: "Reset #69312 race: unlockAndRun vs Reset(future) with no reader on t.C",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 50000, Edges: 200000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("ResetReturnsTrueWhenUnread", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				return s.ResetResult && s.Timer.ValuesConsumed == 0 && s.Timer.IsSending == 0
			}),
			sr.Invariant("NoStaleValueAfterReset", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				return s.Timer.ChanQCount == 0
			}),
		},
	}
}

// StopRecvRace3Way models the full 3-way concurrency race:
//   - Runner calls maybeRunChan()/unlockAndRun()
//   - Stopper calls t.Stop()
//   - Receiver calls non-blocking receive (`select { case <-t.C: default: }`)
//
// Verifies Go 1.23's exact single-shot timer token conservation law:
// once all threads complete, stopClaimed + valuesConsumed + chanQCount == 1,
// AND if Stop() returned true then chanQCount == 0 && valuesConsumed == 0.
func StopRecvRace3Way(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "stop_recv_race_3way",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			sched.ClearSetupContext()

			var stopper, receiver *rtshim.Thread
			runner := sched.AddThread("runner", func() {
				inst.MaybeRunChan()
			})
			stopper = sched.AddThread("stopper", func() {
				stopped := inst.Stop()
				stopper.BoolResult = stopped
				stopper.HasBoolRes = true
			})
			receiver = sched.AddThread("receiver", func() {
				val, ok := inst.ChanRecv(false) // non-blocking select { case <-t.C: default: }
				receiver.RecvVal = val
				receiver.RecvOK = ok
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if runner.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				if stopper.HasBoolRes {
					st.StopDone = true
					st.StopResult = stopper.BoolResult
				}
				if receiver.Status == rtshim.ThreadDone {
					st.RecvDone = true
					st.RecvGotValue = receiver.RecvOK
					st.RecvValSeq = uint64(receiver.RecvVal)
				}
				if st.AllDone {
					stopClaimed := 0
					if st.StopResult {
						stopClaimed = 1
					}
					total := stopClaimed + st.Timer.ValuesConsumed + int(st.Timer.ChanQCount)
					if total != 1 {
						st.Diagnostic = fmt.Sprintf(
							"CONSERVATION VIOLATION (#69312 3-way): stopClaimed=%d + consumed=%d + buffered=%d = %d (expected 1)",
							stopClaimed, st.Timer.ValuesConsumed, st.Timer.ChanQCount, total,
						)
					}
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "stop_recv_race_3way",
		Description: "3-way race: unlockAndRun vs Stop() vs non-blocking <-t.C (exact token conservation)",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 100000, Edges: 400000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("NoDoubleToken", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				stopClaimed := 0
				if s.StopResult {
					stopClaimed = 1
				}
				return stopClaimed+s.Timer.ValuesConsumed+int(s.Timer.ChanQCount) <= 1
			}),
			sr.Invariant("ExactTokenConservation", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				stopClaimed := 0
				if s.StopResult {
					stopClaimed = 1
				}
				return stopClaimed+s.Timer.ValuesConsumed+int(s.Timer.ChanQCount) == 1 && s.Timer.IsSending == 0
			}),
			sr.Invariant("NoStaleAfterStopTrue", func(s SimState) bool {
				if !s.AllDone || !s.StopResult {
					return true
				}
				return s.Timer.ChanQCount == 0 && s.Timer.ValuesConsumed == 0
			}),
		},
	}
}

// TickerConcurrent69880 models the follow-up regression golang/go#69880 introduced
// by CL 611496 (and still present in CL 617497), fixed for tickers by CL 620136:
//
// A periodic Ticker (period=1) has up to 9 concurrent maybeRunChan()/unlockAndRun()
// invocations overlapping as virtual time advances. Under CL 611496 and CL 617497,
// the 8-bit `isSending atomic.Uint8` bitmask overflows on the 9th concurrent firing
// and triggers `throw("too many concurrent timer firings")`.
//
// Symmetry breaking: runners 0..8 are dispatched in canonical index order (runner k
// can only enter unlockAndRun after runner k-1 has released t.mu and updated t.when),
// and runners paused at `lock:t.sendLock` drain in FIFO order. This keeps the state
// space tiny (<250 states) while executing all 9 real unlockAndRun goroutines
// through verbatim runtime/time.go.
func TickerConcurrent69880(f rt.Factory) Scenario {
	const numRunners = 9

	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "ticker_concurrent_69880",
		Factory:  f,
		CustomKey: func(s SimState) string {
			return fmt.Sprintf("%s:tick:started=%d:done=%d:throw=%s",
				s.Revision, s.RunnersStart, s.RunnersDone, s.Timer.ThrowMsg)
		},
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 1) // Ticker: period = 1
			sched.ClearSetupContext()

			runners := make([]*rtshim.Thread, numRunners)
			for i := 0; i < numRunners; i++ {
				runners[i] = sched.AddThread(fmt.Sprintf("tick%d", i), func() {
					inst.MaybeRunChan()
				})
			}

			// Track how many runners have started and how many have finished.
			// Action codes:
			//   0 = advance next unstarted runner (or active pre-sendLock runner) to `lock:t.sendLock`
			//   1 = advance oldest paused runner (holding/waiting at sendLock) to completion
			nextToStart := 0
			nextToDrain := 0

			sf := StepFunc{
				Enabled: func(sched *rtshim.Scheduler, inst rt.Instance) []StepChoice {
					if sched.ThrowMsg != "" {
						return nil
					}
					var choices []StepChoice
					// Can start next runner if previous runner (if any) has already released t.mu.
					if nextToStart < numRunners {
						snap := inst.Snapshot()
						if snap.MuOwner == "" {
							choices = append(choices, StepChoice{
								Code:   0,
								Action: fmt.Sprintf("fire_tick%d_to_sendLock", nextToStart),
							})
						}
					}
					// Can drain oldest runner that is already started and paused at/after lock:t.sendLock.
					if nextToDrain < nextToStart && runners[nextToDrain].Status == rtshim.ThreadReady {
						choices = append(choices, StepChoice{
							Code:   1,
							Action: fmt.Sprintf("complete_tick%d_send", nextToDrain),
						})
					}
					return choices
				},
				Apply: func(sched *rtshim.Scheduler, inst rt.Instance, code int) error {
					switch code {
					case 0:
						idx := nextToStart
						nextToStart++
						// Ensure virtual clock is at least t.when so ticker is due.
						if w := inst.Snapshot().When; w > sched.Now {
							sched.Now = w
						}
						t := runners[idx]
						// Step runner through lock:t.mu -> unlockAndRun(set isSending, t.unlock())
						// up to its yield at lock:t.sendLock (or throw / done).
						for t.Status == rtshim.ThreadReady && t.Point != "lock:t.sendLock" {
							if err := sched.Step(t.ID); err != nil {
								return err
							}
							if sched.ThrowMsg != "" {
								return nil
							}
						}
						return nil
					case 1:
						idx := nextToDrain
						nextToDrain++
						t := runners[idx]
						for t.Status == rtshim.ThreadReady {
							if err := sched.Step(t.ID); err != nil {
								return err
							}
							if sched.ThrowMsg != "" {
								return nil
							}
						}
						return nil
					default:
						return fmt.Errorf("unknown step code %d", code)
					}
				},
			}

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = numRunners
				st.RunnersStart = nextToStart
				done := 0
				for _, r := range runners {
					if r.Status == rtshim.ThreadDone {
						done++
					}
				}
				st.RunnersDone = done
				if st.Timer.ThrowMsg != "" {
					st.Diagnostic = fmt.Sprintf("FATAL RUNTIME THROW (#69880 ticker): %s", st.Timer.ThrowMsg)
				}
			}
			return sched, inst, sf, fin
		},
	}

	return Scenario{
		Name:        "ticker_concurrent_69880",
		Description: "Follow-up regression #69880: 9 concurrent Ticker firings overflowing uint8 isSending bitmask",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 10000, Edges: 50000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("IsSendingZeroOnQuiescence", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				return s.Timer.IsSending == 0
			}),
		},
	}
}

// TimerResetConcurrent69969 models the follow-up regression golang/go#69969
// present in CL 611496, CL 617497, AND CL 620136, and finally fixed by CL 621616:
//
// A one-shot Timer (period=0) fires (`unlockAndRun` sets isSending, unlocks t.mu,
// pauses before `lock(&t.sendLock)`), then Reset(now) re-arms it while `sendLock`
// is free, allowing a 2nd..9th concurrent `unlockAndRun` to pile up in the
// pre-`sendLock` window. On the 9th firing, CL 611496 / CL 617497 / CL 620136
// overflow the 8-bit `isSending atomic.Uint8` and crash with
// `throw("too many concurrent timer firings")`. CL 621616 (`atomic.Int32`) passes
// cleanly and drains `isSending` back to 0.
func TimerResetConcurrent69969(f rt.Factory) Scenario {
	const numRunners = 9

	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "timer_reset_concurrent_69969",
		Factory:  f,
		CustomKey: func(s SimState) string {
			return fmt.Sprintf("%s:reset:fire=%d:reset=%d:done=%d:when=%d:throw=%s",
				s.Revision, s.RunnersStart, s.ResetsDone, s.RunnersDone, s.Timer.When, s.Timer.ThrowMsg)
		},
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0) // One-shot Timer: period = 0
			sched.ClearSetupContext()

			runners := make([]*rtshim.Thread, numRunners)
			for i := 0; i < numRunners; i++ {
				runners[i] = sched.AddThread(fmt.Sprintf("fire%d", i), func() {
					inst.MaybeRunChan()
				})
			}
			resetters := make([]*rtshim.Thread, numRunners-1)
			for i := 0; i < numRunners-1; i++ {
				resetters[i] = sched.AddThread(fmt.Sprintf("reset%d", i), func() {
					inst.Reset(sched.Now, 0)
				})
			}

			nextFire := 0
			nextReset := 0
			nextDrain := 0

			sf := StepFunc{
				Enabled: func(sched *rtshim.Scheduler, inst rt.Instance) []StepChoice {
					if sched.ThrowMsg != "" {
						return nil
					}
					var choices []StepChoice
					snap := inst.Snapshot()
					// Step 0: Fire timer if armed (when > 0) and t.mu is free.
					if nextFire < numRunners && snap.When > 0 && snap.MuOwner == "" {
						choices = append(choices, StepChoice{
							Code:   0,
							Action: fmt.Sprintf("fire%d_to_sendLock", nextFire),
						})
					}
					// Step 1: Reset timer if disarmed (when == 0) and sendLock & t.mu are free.
					if nextReset < numRunners-1 && nextReset < nextFire && snap.When == 0 && snap.SendLockOwner == "" && snap.MuOwner == "" {
						choices = append(choices, StepChoice{
							Code:   1,
							Action: fmt.Sprintf("reset%d_rearm", nextReset),
						})
					}
					// Step 2: Drain oldest paused runner through lock(&t.sendLock) to completion.
					if nextDrain < nextFire && runners[nextDrain].Status == rtshim.ThreadReady {
						choices = append(choices, StepChoice{
							Code:   2,
							Action: fmt.Sprintf("complete_fire%d_send", nextDrain),
						})
					}
					return choices
				},
				Apply: func(sched *rtshim.Scheduler, inst rt.Instance, code int) error {
					switch code {
					case 0:
						idx := nextFire
						nextFire++
						t := runners[idx]
						for t.Status == rtshim.ThreadReady && t.Point != "lock:t.sendLock" {
							if err := sched.Step(t.ID); err != nil {
								return err
							}
							if sched.ThrowMsg != "" {
								return nil
							}
						}
						return nil
					case 1:
						idx := nextReset
						nextReset++
						t := resetters[idx]
						for t.Status == rtshim.ThreadReady {
							if err := sched.Step(t.ID); err != nil {
								return err
							}
							if sched.ThrowMsg != "" {
								return nil
							}
						}
						return nil
					case 2:
						idx := nextDrain
						nextDrain++
						t := runners[idx]
						for t.Status == rtshim.ThreadReady {
							if err := sched.Step(t.ID); err != nil {
								return err
							}
							if sched.ThrowMsg != "" {
								return nil
							}
						}
						return nil
					default:
						return fmt.Errorf("unknown step code %d", code)
					}
				},
			}

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = numRunners
				st.RunnersStart = nextFire
				st.ResetsDone = nextReset
				done := 0
				for _, r := range runners {
					if r.Status == rtshim.ThreadDone {
						done++
					}
				}
				st.RunnersDone = done
				if st.Timer.ThrowMsg != "" {
					st.Diagnostic = fmt.Sprintf("FATAL RUNTIME THROW (#69969 Timer Reset): %s", st.Timer.ThrowMsg)
				}
			}
			return sched, inst, sf, fin
		},
	}

	return Scenario{
		Name:        "timer_reset_concurrent_69969",
		Description: "Follow-up regression #69969: 9 concurrent Timer Reset+unlockAndRun firings overflowing uint8 isSending",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 20000, Edges: 80000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("IsSendingZeroOnQuiescence", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				return s.Timer.IsSending == 0
			}),
		},
	}
}
