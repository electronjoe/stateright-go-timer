# Architecture & Trust Boundary

## 1. Why Go's `runtime/time.go` Differs from Single-Threaded Protocol Verification

In single-threaded protocol libraries (such as `librdkafka` or `etcd-io/raft`), Stateright's `Next(state)` can invoke pure state-machine transitions directly on a replayed struct. By contrast, [`golang/go#69312`](https://github.com/golang/go/issues/69312) and its follow-up regressions (`#69880`, `#69969`) are **multi-thread lock and atomic interleaving bugs inside Go's `package runtime`** (`src/runtime/time.go`):

- `(*timer).unlockAndRun` acquires `t.mu`, copies `(f, arg, seq)`, clears `t.when = 0` (or advances `t.when` for tickers), updates `isSending` (in CL 611496+), releases `t.mu`, **[preemption window]**, acquires `t.sendLock`, checks `t.seq != seq`, and calls `sendTime(c, seq)` (which locks `c.lock`).
- `(*timer).stop` and `(*timer).modify` acquire `t.sendLock`, acquire `t.mu`, compute `pending`, bump `t.seq++`, release `t.mu`, and call `timerchandrain(c)` (`stop` releases `t.sendLock` before draining; `modify` drains before releasing `t.sendLock`).
- `chanrecv` calls `c.timer.maybeRunChan()` outside `c.lock`, then locks `c.lock`, calling `blockTimerChan(c)` / `unblockTimerChan(c)` when parking/waking.

Directly compiling Stateright yield hooks *inside* a custom-built `GOROOT/src/runtime` runs into two severe obstacles:
1. `runtime/time.go` executes in `systemstack`/`nosplit`/`mp.locks > 0` contexts where normal Go blocking/IPC deadlocks the scheduler or breaks `nosplit` limits.
2. Live runtime background activity (`sysmon`, GC, P-stealing) breaks Stateright's strict replay determinism (`Model.Replay`) and makes 9-way concurrent exploration (`#69880`/`#69969`) intractably slow.

## 2. Our Hybrid Solution (Verbatim `runtime/time.go` + Deterministic Cooperative Seam)

We separate the problem cleanly into **two complementary layers**:

### Layer A — Verbatim `src/runtime/time.go` under Cooperative Stateright-TL (`internal/rt/*`, `internal/rtshim/`)
1. **Zero logic edits to `runtime/time.go`:**
   We snapshot the exact upstream `src/runtime/time.go` at all 5 historical commits in `upstream/`:
   - `go1.23.0` (`d0051be847`)
   - CL `611496` (`2ebaff4890`)
   - CL `617497` (`ce60f70374`)
   - CL `620136` (`48849e0866`)
   - CL `621616` (`6a49f81edc`)
   `tools/gen_revisions.py` generates `internal/rt/<rev>/time_upstream.go` by changing **only**:
   - `package runtime` → `package <rev>`
   - 3 internal stdlib import paths (`internal/abi`, `internal/runtime/atomic`, `runtime/internal/sys`) → `internal/rtshim/{abi,atomic,sys}`
   - 8 runtime-only `//go:` compiler directives (`linkname`, `systemstack`, `nowritebarrierrec`, `yeswritebarrierrec`)
   `make check-fidelity` (`tools/check_fidelity.py`) enforces that **0 lines of Go code or logic differ** across all 6,886 lines.

2. **Cooperative single-turn scheduler (`internal/rtshim/sched.go`):**
   - Strictly one simulated runtime goroutine executes at a time (verified race-free under `go test -race`).
   - Every `lock(&m)` offers a cooperative preemption point before acquiring an uncontended lock (and blocks in `ThreadWaitingLock` when contended until `unlock(&m)` wakes it).
   - `timerchandrain(c)` offers an explicit preemption point before checking `c.qcount`.
   - `throw(msg)` cleanly unwinds the throwing thread and records `ThrowMsg` on the Stateright state so `NoRuntimeThrow` immediately reports the exact counterexample trace.
   - `Scheduler.Abort()` cleanly unwinds and joins all goroutines after every Stateright `Next(state)` replay (`TestNoGoroutineLeaks` asserts zero goroutine leaks).

3. **Soundness of State Keys (Avoid Stack-Local False Merging):**
   - For the 2- and 3-thread `#69312` race scenarios (`stop_race_69312`, `stop_race_heap_69312`, `reset_race_69312`, `stop_recv_race_3way`), goroutines carry stack-local variables across yield points (e.g., `stop()`'s local `pending` and `unlockAndRun()`'s local `seq`). Two schedules can temporarily have identical `(ThreadPoints, TimerSnapshot)` while holding different stack-local `pending` values! Therefore, these scenarios use the exact schedule prefix (`Steps`) as the canonical Stateright key—100% sound with zero possibility of unsound state merging.
   - For the 9-runner concurrency scenarios (`ticker_concurrent_69880`, `timer_reset_concurrent_69969`), runners are dispatched in canonical index order and drained FIFO. Because `isSending`'s overflow condition (`sys.TrailingZeros8(^v) == 8`) depends solely on the popcount of set bits (`started - done`), merging by `(started, resets, done, when, throw)` is an exact bisimulation that collapses the Catalan tree from >30,000 states to 55 / 99 states.

### Layer B — Zero-Stateright Unmodified Toolchain Witness (`tests/repro_real_go_test.go`)
- Runs directly on the completely unmodified **`go1.23.0`** binary (`GOTOOLCHAIN=go1.23.0 go test -v ./tests/...`) vs. **`go1.24.10`** (`go test -v ./tests/...`).
- Confirms that the exact `#69312` `Stop()` and `Reset()` deadlocks discovered by Stateright-TL manifest in <0.25s on the real `go1.23.0` runtime and disappear on the fixed runtime.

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

- `runner:lock:t.mu` — `maybeRunChan` / `timers.run` acquires `t.mu`, sets `t.when = 0` (and sets `isSending` in CL 611496+), releases `t.mu`, and pauses right before `lock(&t.sendLock)`.
- `stopper:lock:t.sendLock` / `stopper:lock:t.mu` — `t.stop()` acquires `t.sendLock`, acquires `t.mu`, reads `t.when` (and `t.isSending`), increments `t.seq++`, releases both locks, and pauses before `timerchandrain`.
- `runner:lock:t.sendLock` — `unlockAndRun` acquires `t.sendLock`, checks `t.seq != seq`, skips or performs `sendTime`, clears `isSending`, and releases `t.sendLock`.
- `stopper:timerchandrain` — `t.stop()` checks/drains `t.C`, returns `pending`, and if `!pending`, enters blocking `chanrecv(c, true)` (which deadlocks in `park:chanrecv` under `go1.23.0`).
