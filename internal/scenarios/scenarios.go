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

// Reusable CTL* branching-time properties evaluated by Stateright-TL v0.4.

func ctlStarIsSendingDrainable() sr.Property[SimState] {
	isPos := sr.Atom("isSending_gt_0", func(s SimState) bool { return s.Timer.IsSending > 0 })
	isZero := sr.Atom("isSending_eq_0", func(s SimState) bool { return s.Timer.IsSending == 0 })
	// AG (isSending > 0 -> EF (isSending == 0))
	return sr.CTLStar("CTLStar_IsSendingAlwaysDrainable",
		isPos.Implies(isZero.Eventually().Exists()).Always().ForAll())
}

func ctlStarStopFalseDelivers() sr.Property[SimState] {
	stopFalse := sr.Atom("stop_returned_false", func(s SimState) bool { return s.StopDone && !s.StopResult })
	delivered := sr.Atom("value_delivered", func(s SimState) bool {
		return s.Timer.ValuesConsumed > 0 || s.Timer.ChanQCount > 0
	})
	// AG (stop_returned_false -> AF (value_delivered))
	return sr.CTLStar("CTLStar_StopFalseGuaranteesDelivery",
		stopFalse.Implies(delivered.Eventually().ForAll()).Always().ForAll())
}

func ctlStarStopTrueNoStale() sr.Property[SimState] {
	stopTrue := sr.Atom("stop_returned_true", func(s SimState) bool { return s.StopDone && s.StopResult })
	clean := sr.Atom("no_value_present", func(s SimState) bool {
		return s.Timer.ChanQCount == 0 && s.Timer.ValuesConsumed == 0
	})
	// AG (stop_returned_true -> AG (chan_q == 0 && consumed == 0))
	return sr.CTLStar("CTLStar_StopTrueNeverLeavesStale",
		stopTrue.Implies(clean.Always().ForAll()).Always().ForAll())
}

func ctlStarResetNoStaleEver() sr.Property[SimState] {
	resetDone := sr.Atom("reset_done", func(s SimState) bool { return s.ResetDone })
	empty := sr.Atom("chan_empty", func(s SimState) bool { return s.Timer.ChanQCount == 0 })
	// AG (reset_done -> AG (chan_q == 0))
	return sr.CTLStar("CTLStar_NoStaleEverAfterReset",
		resetDone.Implies(empty.Always().ForAll()).Always().ForAll())
}

func ctlStarCanAlwaysComplete() sr.Property[SimState] {
	done := sr.Atom("all_done", func(s SimState) bool { return s.AllDone })
	// AG EF AllDone (expressed natively in CTL*, cross-checked against AlwaysReachable)
	return sr.CTLStar("CTLStar_AlwaysCanComplete",
		done.Eventually().Exists().Always().ForAll())
}

// AllForRevision constructs all 12 verification scenarios for a given
// runtime/time.go revision.
func AllForRevision(f rt.Factory) []Scenario {
	return []Scenario{
		StopRace69312(f),
		StopRaceHeap69312(f),
		ResetRace69312(f),
		StopRecvRace3Way(f),
		ResetRecvRace3Way(f),
		SelectUnblockHeapRace(f),
		TickerConcurrent69880(f),
		TimerResetConcurrent69969(f),
		SeqStopStop80760(f),
		SeqStopReset80760(f),
		CL811520MultiFireStopAfterRecv(f),
		CL811520MultiFireResetAfterRecv(f),
	}
}

// StopRace69312 models the core golang/go#69312 race on the lazy channel path:
//   - Runner calls t.maybeRunChan() at now >= t.when (entering unlockAndRun)
//   - Stopper executes Go's classic idiom: if !t.Stop() { <-t.C }
func StopRace69312(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "stop_race_69312",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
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
			// Differential CTL AG EF checked on BOTH stateright-tl v0.4 and upstream stateright!
			sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool {
				return s.AllDone
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarCanAlwaysComplete(),
			ctlStarStopFalseDelivers(),
			ctlStarStopTrueNoStale(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// StopRaceHeap69312 models golang/go#69312 on the P-heap path:
// timers.check(now) -> timers.run(now) -> unlockAndRun(now) vs `if !t.Stop() { <-t.C }`.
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
			sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool {
				return s.AllDone
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarCanAlwaysComplete(),
			ctlStarStopFalseDelivers(),
			ctlStarStopTrueNoStale(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// ResetRace69312 models golang/go#69312 for Timer.Reset:
// Runner fires gen-1 via maybeRunChan()/unlockAndRun(); Resetter calls Reset(500).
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
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarResetNoStaleEver(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// StopRecvRace3Way models the full 3-way race:
// Runner (maybeRunChan) vs Stopper (Stop) vs Receiver (non-blocking <-t.C).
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
				val, ok := inst.ChanRecv(false)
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
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarStopTrueNoStale(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// ResetRecvRace3Way models the full 3-way Reset race:
// Runner (maybeRunChan) vs Resetter (Reset(500)) vs Receiver (non-blocking <-t.C).
// Verifies Go 1.23's exact Reset conservation law: resetClaimed + valuesConsumed == 1
// AND chanQCount == 0 (no stale gen-1 tick left in t.C for gen-2).
func ResetRecvRace3Way(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "reset_recv_race_3way",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			sched.ClearSetupContext()

			var resetter, receiver *rtshim.Thread
			runner := sched.AddThread("runner", func() {
				inst.MaybeRunChan()
			})
			resetter = sched.AddThread("resetter", func() {
				wasActive := inst.Reset(500, 0)
				resetter.BoolResult = wasActive
				resetter.HasBoolRes = true
			})
			receiver = sched.AddThread("receiver", func() {
				val, ok := inst.ChanRecv(false)
				receiver.RecvVal = val
				receiver.RecvOK = ok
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
				if receiver.Status == rtshim.ThreadDone {
					st.RecvDone = true
					st.RecvGotValue = receiver.RecvOK
					st.RecvValSeq = uint64(receiver.RecvVal)
				}
				if st.AllDone {
					resetClaimed := 0
					if st.ResetResult {
						resetClaimed = 1
					}
					total := resetClaimed + st.Timer.ValuesConsumed
					if total != 1 || st.Timer.ChanQCount != 0 {
						st.Diagnostic = fmt.Sprintf(
							"CONSERVATION VIOLATION (#69312 3-way Reset): resetClaimed=%d + consumed=%d = %d, q=%d",
							resetClaimed, st.Timer.ValuesConsumed, total, st.Timer.ChanQCount,
						)
					}
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "reset_recv_race_3way",
		Description: "3-way race: unlockAndRun vs Reset(future) vs non-blocking <-t.C (exact Reset conservation)",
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
				resetClaimed := 0
				if s.ResetResult {
					resetClaimed = 1
				}
				return resetClaimed+s.Timer.ValuesConsumed <= 1
			}),
			sr.Invariant("ExactResetConservation", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				resetClaimed := 0
				if s.ResetResult {
					resetClaimed = 1
				}
				return resetClaimed+s.Timer.ValuesConsumed == 1 && s.Timer.ChanQCount == 0 && s.Timer.IsSending == 0
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarResetNoStaleEver(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// SelectUnblockHeapRace exercises Go 1.23's select-exit zombie-heap path:
// a timer was seated in P's heap via blockTimerChan, then unblocked by another
// select branch winning (unblockTimerChan marks timerZombie while keeping t.when > 0),
// while P's timers.check(now) cleans/runs the heap concurrently with `if !t.Stop() { <-t.C }`.
func SelectUnblockHeapRace(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "select_unblock_heap_race",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			inst.SeedTimerIntoHeap()
			sched.ClearSetupContext()

			var stopper *rtshim.Thread
			sched.AddThread("select_exit", func() {
				// Simulates another select case winning: unblocks t.C (marks timerZombie, t.when stays > 0),
				// then immediately runs idiomatic Stop() + drain.
				inst.UnblockTimerChan()
				stopped := inst.Stop()
				stopper.BoolResult = stopped
				stopper.HasBoolRes = true
				if !stopped {
					inst.ChanRecv(true)
				}
			})
			stopper = sched.Threads[0]
			pcheck := sched.AddThread("p_check", func() {
				inst.CheckTimers(100)
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if pcheck.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				if stopper.HasBoolRes {
					st.StopDone = true
					st.StopResult = stopper.BoolResult
				}
				if st.Deadlocked {
					st.Diagnostic = "DEADLOCK (#69312 select-exit heap path): select unblock + Stop() raced with timers.check->unlockAndRun"
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "select_unblock_heap_race",
		Description: "Select-exit heap zombie race: unblockTimerChan + `if !t.Stop() { <-t.C }` vs timers.check",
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
			sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool {
				return s.AllDone
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarCanAlwaysComplete(),
			ctlStarStopFalseDelivers(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// TickerConcurrent69880 models the follow-up regression golang/go#69880 (Ticker uint8 overflow).
func TickerConcurrent69880(f rt.Factory) Scenario {
	return tickerConcurrentParam(f, 9, true)
}

func tickerConcurrentParam(f rt.Factory, numRunners int, useSymmetry bool) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "ticker_concurrent_69880",
		Factory:  f,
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

			nextToStart := 0
			nextToDrain := 0

			sf := StepFunc{
				Enabled: func(sched *rtshim.Scheduler, inst rt.Instance) []StepChoice {
					if sched.ThrowMsg != "" {
						return nil
					}
					var choices []StepChoice
					if nextToStart < numRunners {
						snap := inst.Snapshot()
						if snap.MuOwner == "" {
							choices = append(choices, StepChoice{
								Code:   0,
								Action: fmt.Sprintf("fire_tick%d_to_sendLock", nextToStart),
							})
						}
					}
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
						if w := inst.Snapshot().When; w > sched.Now {
							sched.Now = w
						}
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
	if useSymmetry {
		h.CustomKey = func(s SimState) string {
			return fmt.Sprintf("%s:tick:started=%d:done=%d:throw=%s",
				s.Revision, s.RunnersStart, s.RunnersDone, s.Timer.ThrowMsg)
		}
	}

	return Scenario{
		Name:        "ticker_concurrent_69880",
		Description: "Follow-up regression #69880: 9 concurrent Ticker firings overflowing uint8 isSending bitmask",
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
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarIsSendingDrainable(),
		},
	}
}

// TimerResetConcurrent69969 models the follow-up regression golang/go#69969 (Timer Reset uint8 overflow).
func TimerResetConcurrent69969(f rt.Factory) Scenario {
	return timerResetConcurrentParam(f, 9, true)
}

func timerResetConcurrentParam(f rt.Factory, numRunners int, useSymmetry bool) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "timer_reset_concurrent_69969",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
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
					if nextFire < numRunners && snap.When > 0 && snap.MuOwner == "" {
						choices = append(choices, StepChoice{
							Code:   0,
							Action: fmt.Sprintf("fire%d_to_sendLock", nextFire),
						})
					}
					if nextReset < numRunners-1 && nextReset < nextFire && snap.When == 0 && snap.SendLockOwner == "" && snap.MuOwner == "" {
						choices = append(choices, StepChoice{
							Code:   1,
							Action: fmt.Sprintf("reset%d_rearm", nextReset),
						})
					}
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
	if useSymmetry {
		h.CustomKey = func(s SimState) string {
			return fmt.Sprintf("%s:reset:fire=%d:reset=%d:done=%d:when=%d:throw=%s",
				s.Revision, s.RunnersStart, s.ResetsDone, s.RunnersDone, s.Timer.When, s.Timer.ThrowMsg)
		}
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
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarIsSendingDrainable(),
		},
	}
}

// SeqStopStop80760 models a SINGLE sequential client goroutine calling:
//
//	ok1 := t.Stop()
//	ok2 := t.Stop()
//
// while P runs maybeRunChan()/unlockAndRun(). Strictly conforms to runtime/time.go's
// single-client-goroutine contract.
//
// FINDINGS:
//   - On go1.23.0: FAILS #69312 (ok1=false, ok2=false, q=0 -> 0 tokens).
//   - On CL 611496, CL 617497, CL 620136, AND CL 621616 (still unfixed in Go 1.24–1.27,
//     open upstream issue golang/go#80760): FAILS SecondStopMustReturnFalse (ok1=true,
//     ok2=true -> double-counts the same voided send as pending twice!).
//
// Also emits explicit invoke/return action labels for bounded linearizability verification
// via `tools/histories.py` + `stateright-history`.
func SeqStopStop80760(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "seq_stop_stop_80760",
		Factory:  f,
		LabelAfter: func(prev SimState, rawAction string, next SimState) string {
			switch rawAction {
			case "owner:init":
				return "stop1_invoke"
			case "owner:between_stop1_stop2":
				return "stop2_invoke"
			}
			if !prev.StopDone && next.StopDone {
				if next.StopResult {
					return "stop1_return_true"
				}
				return "stop1_return_false"
			}
			if !prev.SecondOpDone && next.SecondOpDone {
				if next.SecondOpResult {
					return "stop2_return_true"
				}
				return "stop2_return_false"
			}
			return rawAction
		},
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			sched.ClearSetupContext()

			var ok1Done, ok1Val, ok2Done, ok2Val bool
			runner := sched.AddThread("runner", func() {
				inst.MaybeRunChan()
			})
			sched.AddThread("owner", func() {
				ok1Val = inst.Stop()
				ok1Done = true
				sched.YieldPoint("between_stop1_stop2")
				ok2Val = inst.Stop()
				ok2Done = true
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if runner.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				st.StopDone = ok1Done
				st.StopResult = ok1Val
				st.SecondOpDone = ok2Done
				st.SecondOpResult = ok2Val
				if ok1Done && ok2Done && ok1Val && ok2Val {
					st.Diagnostic = "VIOLATION (open golang/go#80760): sequential t.Stop(); t.Stop() returned true TWICE (double-counting voided isSending > 0)"
				} else if st.AllDone && !ok1Val && !ok2Val && st.Timer.ChanQCount == 0 {
					st.Diagnostic = "VIOLATION (#69312): sequential t.Stop(); t.Stop() returned false, false with 0 values delivered"
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "seq_stop_stop_80760",
		Description: "Sequential single-owner `t.Stop(); t.Stop()` vs unlockAndRun — catches #69312 (go1.23.0) AND open Go 1.24–1.27 bug #80760 (CL 611496..621616)",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 50000, Edges: 200000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("SecondStopMustReturnFalse", func(s SimState) bool {
				if !s.SecondOpDone {
					return true
				}
				return !s.SecondOpResult
			}),
			sr.Invariant("ExactSingleStopClaim", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				c := 0
				if s.StopResult {
					c++
				}
				if s.SecondOpResult {
					c++
				}
				return c+int(s.Timer.ChanQCount) == 1 && s.Timer.IsSending == 0
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarIsSendingDrainable(),
		},
	}
}

// SeqStopReset80760 models the exact sync.Pool / fasthttp pattern from open
// golang/go#80760: a SINGLE sequential owner calls `ok1 := t.Stop()` (release),
// then immediately `ok2 := t.Reset(500)` (acquire), while P runs unlockAndRun.
// Because Stop() already disarmed the timer, Reset() MUST return false.
func SeqStopReset80760(f rt.Factory) Scenario {
	h := Harness{
		Revision: f.Meta.Name,
		Scenario: "seq_stop_reset_80760",
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0)
			sched.ClearSetupContext()

			var ok1Done, ok1Val, ok2Done, ok2Val bool
			runner := sched.AddThread("runner", func() {
				inst.MaybeRunChan()
			})
			sched.AddThread("owner", func() {
				ok1Val = inst.Stop()
				ok1Done = true
				sched.YieldPoint("between_stop_and_reset")
				ok2Val = inst.Reset(500, 0)
				ok2Done = true
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if runner.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				st.StopDone = ok1Done
				st.StopResult = ok1Val
				st.SecondOpDone = ok2Done
				st.SecondOpResult = ok2Val
				st.ResetDone = ok2Done
				st.ResetResult = ok2Val
				if ok1Done && ok2Done && ok2Val {
					st.Diagnostic = "VIOLATION (open golang/go#80760): sequential t.Stop(); t.Reset(d) saw Reset() return true on an already-stopped pooled timer"
				} else if st.AllDone && !ok1Val && !ok2Val && st.Timer.ChanQCount == 0 {
					st.Diagnostic = "VIOLATION (#69312): sequential t.Stop(); t.Reset(d) returned false, false with 0 values delivered"
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        "seq_stop_reset_80760",
		Description: "Sequential sync.Pool `t.Stop(); t.Reset(d)` vs unlockAndRun — catches #69312 (go1.23.0) AND open Go 1.24–1.27 bug #80760 (CL 611496..621616)",
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 50000, Edges: 200000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("ResetAfterStopMustReturnFalse", func(s SimState) bool {
				if !s.SecondOpDone {
					return true
				}
				return !s.SecondOpResult
			}),
			sr.Invariant("NoLostOrDoubleClaim", func(s SimState) bool {
				if !s.AllDone {
					return true
				}
				c := 0
				if s.StopResult {
					c++
				}
				if s.SecondOpResult {
					c++
				}
				return c == 1 && s.Timer.ChanQCount == 0 && s.Timer.IsSending == 0
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarResetNoStaleEver(),
			ctlStarIsSendingDrainable(),
		},
	}
}

// CL811520MultiFireStopAfterRecv tests a single sequential owner executing:
//
//	_ = t.Reset(now) // re-arms gen-2 while gen-1 unlockAndRun is paused before sendLock
//	<-t.C            // gen-2 fires via maybeRunChan, delivers, and is received!
//	ok := t.Stop()   // MUST return false: gen-2 was ALREADY received from <-t.C!
//
// Pending upstream Gerrit CL 811520 (PR #80762) records `t.sendSeq = seq` under t.mu
// in unlockAndRun but never clears `t.sendSeq` when gen-2 commits under t.sendLock.
// Because gen-1 is still paused before lock(&t.sendLock), `t.isSending.Load() == 1 > 0`
// AND `t.sendSeq (2) == t.seq (2)` both remain true AFTER `<-t.C` returns — causing
// `t.Stop()` to falsely return true!
func CL811520MultiFireStopAfterRecv(f rt.Factory) Scenario {
	return cl811520MultiFireAfterRecv(f, false)
}

// CL811520MultiFireResetAfterRecv tests the Reset variant of the exact same
// 2-firing bug in pending Gerrit CL 811520 (`t.Reset(now); <-t.C; t.Reset(future)`),
// directly violating CL 811520's own TestStopThenResetResult comment ("Reset does
// not report an active timer ... once the timer's value has been received").
func CL811520MultiFireResetAfterRecv(f rt.Factory) Scenario {
	return cl811520MultiFireAfterRecv(f, true)
}

func cl811520MultiFireAfterRecv(f rt.Factory, useReset bool) Scenario {
	scenName := "cl811520_multifire_stop_after_recv"
	opLabel := "Stop()"
	propName := "StopAfterRecvMustReturnFalse"
	if useReset {
		scenName = "cl811520_multifire_reset_after_recv"
		opLabel = "Reset(500)"
		propName = "ResetAfterRecvMustReturnFalse"
	}

	h := Harness{
		Revision: f.Meta.Name,
		Scenario: scenName,
		Factory:  f,
		Build: func(f rt.Factory) (*rtshim.Scheduler, rt.Instance, StepFunc, FinalizeFunc) {
			sched := rtshim.NewScheduler(100)
			inst := f.New(sched)
			sched.SetSetupContext()
			inst.CreateChanTimer(100, 0) // gen-1 due at now=100
			sched.ClearSetupContext()

			var r1Done, r1Val, recvDone, op2Done, op2Val bool
			var recvVal uintptr

			fire1 := sched.AddThread("fire1", func() {
				inst.MaybeRunChan()
			})
			sched.AddThread("owner", func() {
				// 1. Re-arm timer for gen-2 at now=100 (due immediately).
				r1Val = inst.Reset(100, 0)
				r1Done = true
				// 2. Receive gen-2 from t.C (triggers maybeRunChan -> unlockAndRun for seq=2).
				recvVal, recvDone = inst.ChanRecv(true)
				// 3. Immediately call Stop() or Reset(500) AFTER receiving gen-2's value.
				// Because the timer already fired and was received, this MUST return false!
				if useReset {
					op2Val = inst.Reset(500, 0)
				} else {
					op2Val = inst.Stop()
				}
				op2Done = true
			})

			fin := func(_ *rtshim.Scheduler, _ rt.Instance, st *SimState) {
				st.RunnersTotal = 1
				if fire1.Status == rtshim.ThreadDone {
					st.RunnersDone = 1
				}
				st.ResetDone = r1Done
				st.ResetResult = r1Val
				st.RecvDone = recvDone
				st.RecvGotValue = recvDone
				st.RecvValSeq = uint64(recvVal)
				st.SecondOpDone = op2Done
				st.SecondOpResult = op2Val
				if op2Done && op2Val {
					st.Diagnostic = fmt.Sprintf(
						"VIOLATION (pending CL 811520 bug): %s returned TRUE right after gen-2 was delivered and received via <-t.C (stale fire1 kept isSending=%d > 0 while sendSeq==t.seq==%d was never cleared on commit)",
						opLabel, st.Timer.IsSending, st.Timer.Seq,
					)
				}
			}
			return sched, inst, defaultThreadStepFunc(), fin
		},
	}

	return Scenario{
		Name:        scenName,
		Description: fmt.Sprintf("Single-owner `Reset(now); <-t.C; %s` vs paused gen-1 fire — catches 2-firing sendSeq bug in pending Gerrit CL 811520", opLabel),
		Revision:    f.Meta,
		Model:       h.BuildModel(),
		Limits:      sr.Limits{States: 50000, Edges: 200000},
		Properties: []sr.Property[SimState]{
			sr.Invariant("NoRuntimeThrow", func(s SimState) bool {
				return s.Timer.ThrowMsg == ""
			}),
			sr.Invariant("NoDeadlock", func(s SimState) bool {
				return !s.Deadlocked
			}),
			sr.Invariant(propName, func(s SimState) bool {
				if !s.SecondOpDone {
					return true
				}
				return !s.SecondOpResult
			}),
			sr.AlwaysReachable("AlwaysCanComplete", func(s SimState) bool {
				return s.AllDone
			}),
		},
		CTLStarProperties: []sr.Property[SimState]{
			ctlStarCanAlwaysComplete(),
			ctlStarIsSendingDrainable(),
		},
	}
}
