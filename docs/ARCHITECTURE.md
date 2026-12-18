# Architecture & Trust Boundary

## 1. Why Go's `runtime/time.go` Differs from Single-Threaded Protocol Verification

In single-threaded protocol libraries (such as `librdkafka` or `etcd-io/raft`), Stateright's `Next(state)` can invoke pure state-machine transitions directly on a replayed struct. By contrast, [`golang/go#69312`](https://github.com/golang/go/issues/69312), its two follow-up crash regressions ([`#69880`](https://github.com/golang/go/issues/69880), [`#69969`](https://github.com/golang/go/issues/69969)), and the still-open Go 1.24–1.27 double-counting bug ([`#80760`](https://github.com/golang/go/issues/80760)) are **multi-thread lock and atomic interleaving bugs inside Go's `package runtime`** (`src/runtime/time.go`):

- `(*timer).unlockAndRun` acquires `t.mu`, copies `(f, arg, seq)`, clears `t.when = 0` (or advances `t.when` for tickers), updates `isSending` (in CL 611496+), releases `t.mu`, **[preemption window]**, acquires `t.sendLock`, decrements/clears `isSending`, checks `t.seq != seq`, and calls `sendTime(c, seq)` (which locks `c.lock`).
- `(*timer).stop` and `(*timer).modify` acquire `t.sendLock`, acquire `t.mu`, compute `pending`, bump `t.seq++`, check `isSending.Load() > 0`, release `t.mu`, and call `timerchandrain(c)` (`stop` releases `t.sendLock` before draining; `modify` drains before releasing `t.sendLock`).
- `chanrecv` calls `c.timer.maybeRunChan()` outside `c.lock`, then locks `c.lock`, calling `blockTimerChan(c)` / `unblockTimerChan(c)` when parking/waking.

Directly compiling Stateright yield hooks *inside* a custom-built `GOROOT/src/runtime` runs into two severe obstacles:
1. `runtime/time.go` executes in `systemstack`/`nosplit`/`mp.locks > 0` contexts where normal Go blocking/IPC deadlocks the scheduler or breaks `nosplit` limits.
2. Live runtime background activity (`sysmon`, GC, P-stealing) breaks Stateright's strict replay determinism (`Model.Replay`) and makes 9-way concurrent exploration (`#69880`/`#69969`) intractably slow.

## 2. Our Hybrid Solution (Verbatim `runtime/time.go` + Deterministic Cooperative Seam)

We separate verification cleanly into **two complementary layers**:

### Layer A — Verbatim `src/runtime/time.go` under Cooperative Stateright-TL v0.4 (`internal/rt/*`, `internal/rtshim/`)
1. **Zero logic edits to `runtime/time.go`:**
   We snapshot the exact `src/runtime/time.go` across all 7 revisions in `upstream/`:
   - `go1.23.0` (`d0051be847`)
   - CL `611496` (`2ebaff4890`)
   - CL `617497` (`ce60f70374`)
   - CL `620136` (`48849e0866`)
   - CL `621616` (`6a49f81edc`)
   - Pending Gerrit CL `811520` / PR `#80762` (`5141137119` hunks applied to `cl621616`)
   - Proposed `cl811520cas` (`patches/cl811520_cas_fix.patch`: `sendSeq atomic.Uintptr` + `CompareAndSwap(seq, 0)`)
   `tools/gen_revisions.py` generates `internal/rt/<rev>/time_upstream.go` by changing **only**:
   - `package runtime` → `package <rev>`
   - 3 internal stdlib import paths (`internal/abi`, `internal/runtime/atomic`, `runtime/internal/sys`) → `internal/rtshim/{abi,atomic,sys}`
   - 8 runtime-only `//go:` compiler directives (`linkname`, `systemstack`, `nowritebarrierrec`, `yeswritebarrierrec`)
   `make check-fidelity` (`tools/check_fidelity.py`) enforces that **0 lines of Go code or logic differ** across all 9,687 lines.

2. **Cooperative single-turn scheduler (`internal/rtshim/sched.go`):**
   - Strictly one simulated runtime goroutine executes at a time (verified race-free under `go test -race`).
   - Every `lock(&m)` offers a cooperative preemption point before acquiring an uncontended lock (and blocks in `ThreadWaitingLock` when contended until `unlock(&m)` wakes it).
   - `timerchandrain(c)` offers an explicit preemption point before checking `c.qcount`.
   - `throw(msg)` cleanly unwinds the throwing thread and records `ThrowMsg` on the Stateright state so `NoRuntimeThrow` immediately reports the exact counterexample trace.
   - `Scheduler.Abort()` cleanly unwinds and joins all goroutines after every Stateright `Next(state)` replay (`TestNoGoroutineLeaks` asserts zero goroutine leaks).

3. **Stateright-TL v0.4 / `stateright-frontends@1e12dfcf3b` Capabilities Used:**
   - **Differential `CTL AG EF` (`sr.AlwaysReachable`) on `stateright-both`:** Both `stateright-tl` and upstream `stateright` cross-check `AlwaysCanComplete` and report matching finite prefixes to deadlock traps.
   - **Native nested `CTL*` (`sr.CTLStar`) on `stateright-tl`:**
     - `AG (stop_returned_false -> AF value_delivered)` (`CTLStar_StopFalseGuaranteesDelivery`)
     - `AG (stop_returned_true -> AG (chan_q == 0 && consumed == 0))` (`CTLStar_StopTrueNeverLeavesStale`)
     - `AG (reset_done -> AG chan_q == 0)` (`CTLStar_NoStaleEverAfterReset`)
     - `AG (isSending > 0 -> EF isSending == 0)` (`CTLStar_IsSendingAlwaysDrainable`)
     - `AG EF AllDone` (`CTLStar_AlwaysCanComplete`)
   - **Bounded Linearizability History Oracle (`tools/histories.py` + `stateright-history`):**
     - Projects `seq_stop_stop_80760`'s recorded `sr-evidence/1` graph onto a 1-bit linearizable register (initial value `1 = active`; `stop1` is `write(0)`; sequential `stop2` is `read()` returning `1` on `true` / `0` on `false`).
     - `stateright-history` independently detects the open `#80760` stale-read linearizability violation (`stop2` returns `1` strictly after `stop1`'s `write(0)` completed).
   - **Audited Bisimulation / Symmetry Reduction (`TestSymmetryReductionBisimulationAudit`):**
     - For the 2- and 3-thread race scenarios (`stop_race_69312`, `stop_race_heap_69312`, `reset_race_69312`, `stop_recv_race_3way`, `reset_recv_race_3way`, `select_unblock_heap_race`, `seq_stop_stop_80760`, `seq_stop_reset_80760`), exact schedule prefixes (`Steps`) are used as canonical keys so goroutines with differing stack-local variables (`pending`, `seq`) are never unsoundly merged.
     - For the 9-runner concurrency scenarios (`ticker_concurrent_69880`, `timer_reset_concurrent_69969`), `CustomKey` collapses the Catalan tree by `(started, resets, done, when, throw)` (an exact bisimulation because `sys.TrailingZeros8(^v) == 8` depends solely on popcount `started - done`), audited directly against the unreduced exact-schedule graph at `K=4` in `TestSymmetryReductionBisimulationAudit`.

### Layer B — Zero-Stateright Unmodified Toolchain Witnesses (`tests/repro_real_go_test.go`)
- `make repro-go123` (`GOTOOLCHAIN=go1.23.0`): reproduces `#69312` on both `Stop()` and `Reset()` in ~0.25s against unmodified Go 1.23.0.
- `make repro-fixed` (`go1.24.10`): passes `#69312` checks in ~0.11s.
- `make repro-80760` (`RUN_REPRO_80760=1` on `go1.24.10`): reproduces **open `golang/go#80760`** (`sequential t.Stop(); t.Stop()` returning `true, true`) in ~0.04s on unmodified Go 1.24.10!

## 3. Explicit Trust Boundary

| Component | Verbatim Upstream Go Code? | Notes |
|---|---|---|
| `src/runtime/time.go` (`stop`, `modify`, `reset`, `unlockAndRun`, `maybeRunChan`, `blockTimerChan`, `unblockTimerChan`, `timers.check`, `timers.run`, `updateHeap`, `cleanHead`, `adjust`, `siftUp`/`siftDown`) | **Yes — 100% verbatim** (audited by `make check-fidelity`) | All 5 upstream commits compiled unchanged |
| `runtime/chan.go` (`timerchandrain`, `chanrecv`, `sendTime`) | **Shimmed** in `internal/rtshim/sched.go` | Models Go 1.23 `dataqsiz=1` timer channel, `maybeRunChan` outside `c.lock`, `blockTimerChan`/`unblockTimerChan` under `c.lock`, non-blocking `sendTime`, and lock-free `qcount == 0` fast-path in `timerchandrain` |
| `runtime.mutex` (`lock`/`unlock`) | **Shimmed** in `internal/rtshim/sched.go` | Deterministic cooperative mutual exclusion + contention blocking |
| `internal/runtime/atomic` | **Shimmed** in `internal/rtshim/atomic` | Exact `Uint8`/`Uint32`/`Int32`/`Int64` bit/arithmetic semantics under sequential consistency (does not model weak ARM64 memory reorderings) |
| Go scheduler (`proc.go`, `selectgo`, GC, `sysmon`) | **Out of scope** for Stateright layer; exercised by `tests/repro_real_go_test.go` | Bugs living exclusively inside `selectgo` or weak memory ordering outside `time.go` would require extending the shim |

## 4. Mapping Stateright-TL Traces to Independent TLA+ Specs

No TLA+ specification is included in this repository so that independent TLA+/TLC modeling and A/B comparisons remain uncontaminated. Every Stateright-TL transition label maps directly to a concrete runtime synchronization boundary:

- `runner:lock:t.mu` — `maybeRunChan` / `timers.run` acquires `t.mu`, sets `t.when = 0` (and sets/increments `isSending` in CL 611496+), releases `t.mu`, and pauses right before `lock(&t.sendLock)`.
- `stopper:lock:t.sendLock` / `stopper:lock:t.mu` — `t.stop()` acquires `t.sendLock`, acquires `t.mu`, reads `t.when` (and `t.isSending`), increments `t.seq++`, releases both locks, and pauses before `timerchandrain`.
- `runner:lock:t.sendLock` — `unlockAndRun` acquires `t.sendLock`, decrements/clears `isSending`, checks `t.seq != seq`, skips or performs `sendTime`, and releases `t.sendLock`.
- `stopper:timerchandrain` — `t.stop()` checks/drains `t.C`, returns `pending`, and if `!pending`, enters blocking `chanrecv(c, true)` (which deadlocks in `park:chanrecv` under `go1.23.0`).
- `owner:between_stop1_stop2` / `owner:between_stop_and_reset` — boundary between sequential `t.Stop()` and second `t.Stop()` / `t.Reset(d)` where `CL 611496..CL 621616` still see `isSending > 0` from the already-voided firing (`golang/go#80760`).
