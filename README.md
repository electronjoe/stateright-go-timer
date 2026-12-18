# `stateright-go-timer`

Exhaustive finite-state, temporal logic (LTL), differential `CTL AG EF` (`stateright-both`), native nested `CTL*` (`sr.CTLStar`), audited bisimulation/symmetry reduction, and bounded client-history linearizability checking (`stateright-history`) of **verbatim upstream Go 1.23 `src/runtime/time.go`** across [`golang/go#69312`](https://github.com/golang/go/issues/69312), its two follow-up crash regressions ([`#69880`](https://github.com/golang/go/issues/69880), [`#69969`](https://github.com/golang/go/issues/69969)), and the **still-open Go 1.24–1.27 double-counting bug [`golang/go#80760`](https://github.com/golang/go/issues/80760)**—powered by [`ANRGUSC/stateright-frontends`](https://github.com/ANRGUSC/stateright-frontends) (`main` @ [`1e12dfcf3b`](https://github.com/ANRGUSC/stateright-frontends/commit/1e12dfcf3b85)) and [`ANRGUSC/stateright-tl`](https://github.com/ANRGUSC/stateright-tl) (`v0.4` CTL\* + history oracle).

---

## Executive Summary

Go 1.23 redesigned `time.Timer` and `time.Ticker` channels to be unbuffered (`GODEBUG=asynctimerchan=0`), adding `t.sendLock` and `t.seq` to prevent stale sends after `Stop()` or `Reset()`. In **`go1.23.0`**, however, a race between `(*timer).unlockAndRun` and `(*timer).stop`/`(*timer).modify` allowed `Stop()`/`Reset()` to cancel an in-flight delivery via `t.seq++` while returning `false`—causing the classic Go idiom `if !t.Stop() { <-t.C }` to **deadlock permanently** ([`#69312`](https://github.com/golang/go/issues/69312)).

Fixing `#69312` upstream took **four sequential CLs**—and expanding our Stateright-TL suite revealed **all four distinct bugs in this single timer state machine**, including a **still-open Go 1.24–1.27 bug** introduced by the `#69312` fix itself:

1. **`#69312` (`go1.23.0`)**: `Stop()`/`Reset()` cancels a racing `unlockAndRun` via `t.seq++` yet returns `false` → `if !t.Stop() { <-t.C }` deadlocks permanently (caught by safety, LTL, differential `CTL AG EF`, and `CTL*`).
2. **`#69880` (`CL 611496`, `CL 617497`)**: The first `#69312` fix (`isSending atomic.Uint8`) crashes with `throw("too many concurrent timer firings")` under >8 concurrent `Ticker` firings (caught by `NoRuntimeThrow` and `CTL*` `AG (isSending > 0 -> EF isSending == 0)`).
3. **`#69969` (`CL 611496`, `CL 617497`, `CL 620136`)**: Skipping tickers in `CL 620136` still left one-shot `Timer`s crashing with `throw("too many concurrent timer firings")` under >8 concurrent `Reset` + `unlockAndRun` firings—fixed by switching `isSending` to `atomic.Int32` in `CL 621616`.
4. **Open [`#80760`](https://github.com/golang/go/issues/80760) (`CL 611496` through `CL 621616`, still unfixed in Go 1.24–1.27, milestone Go 1.28!)**: Even after `CL 621616`, `t.stop()` and `t.modify()` still check `t.isSending.Load() > 0` without checking whether an earlier `Stop()`/`Reset()` *already* voided that in-flight send via `t.seq++`. A **single sequential client goroutine** calling `t.Stop(); t.Stop()` or `t.Stop(); t.Reset(d)` (e.g., `sync.Pool` timer reuse) gets **`true, true`**—double-counting the same voided firing! Caught in **10 hops** by Stateright-TL, flagged on **141/233 paths** as a linearizability violation by `stateright-history`, and confirmed in **0.04s** on unmodified **`go1.24.10`** (`make repro-80760`).

---

## 5-Revision × 10-Scenario Stateright Differential (`both` + `AG EF`) Matrix

Every cell below was verified with `stateright-both` (`stateright-tl` v0.4 vs. upstream `stateright`, **0 disagreements**, including differential `CTL AG EF` `AlwaysReachable` on both engines) plus `Model.Replay`. Brackets show exact explored state counts.

| Upstream Revision | Commit | `stop_race_69312`<br>*(lazy + `AG EF`)* | `stop_race_heap_69312`<br>*(heap + `AG EF`)* | `reset_race_69312` | `stop_recv_race_3way` | `reset_recv_race_3way` | `select_unblock_heap_race`<br>*(zombie + `AG EF`)* | `ticker_concurrent_69880` | `timer_reset_concurrent_69969` | `seq_stop_stop_80760`<br>*(+ `stateright-history`)* | `seq_stop_reset_80760`<br>*(`sync.Pool` pattern)* |
|---|---|---|---|---|---|---|---|---|---|---|---|
| **`go1.23.0`** | [`d0051be847`](https://github.com/golang/go/commit/d0051be847163f1bedb5a5c68f7827f40b4ef4e4) | **FAIL** `#69312` (`[489]`)<br>[HTML](evidence/go1230_stop_race_69312.html) | **FAIL** `#69312` (`[1,831]`)<br>[HTML](evidence/go1230_stop_race_heap_69312.html) | **FAIL** `#69312` (`[144]`)<br>[HTML](evidence/go1230_reset_race_69312.html) | **FAIL** (`[32,938]`) | **FAIL** (`[27,040]`) | **FAIL** `#69312` (`[1,437]`) | PASS (`[55]`) | PASS (`[99]`) | **FAIL** `#69312` (`[1,003]`) | **FAIL** `#69312` (`[904]`) |
| **CL `611496`**<br>*(1st fix: `uint8`)* | [`2ebaff4890`](https://github.com/golang/go/commit/2ebaff4890596ed6064e2dcbbe5e68bc93bed882) | PASS (`[168]`) | PASS (`[537]`) | PASS (`[144]`) | PASS (`[32,938]`) | PASS (`[27,040]`) | PASS (`[809]`) | **FAIL** `#69880` (`[55]`)<br>[HTML](evidence/cl611496_ticker_69880.html) | **FAIL** `#69969` (`[99]`) | **FAIL** `#80760` (`[1,003]`) | **FAIL** `#80760` (`[904]`) |
| **CL `617497`**<br>*(clear earlier)* | [`ce60f70374`](https://github.com/golang/go/commit/ce60f70374b08e3130bd88fd314b46e45a24c6f0) | PASS (`[168]`) | PASS (`[537]`) | PASS (`[144]`) | PASS (`[32,938]`) | PASS (`[27,040]`) | PASS (`[809]`) | **FAIL** `#69880` (`[55]`) | **FAIL** `#69969` (`[99]`) | **FAIL** `#80760` (`[1,003]`) | **FAIL** `#80760` (`[904]`) |
| **CL `620136`**<br>*(skip tickers)* | [`48849e0866`](https://github.com/golang/go/commit/48849e0866f64a40d04a9151e44e5a73acdfc17b) | PASS (`[168]`) | PASS (`[537]`) | PASS (`[144]`) | PASS (`[32,938]`) | PASS (`[27,040]`) | PASS (`[809]`) | PASS (`[55]`) | **FAIL** `#69969` (`[99]`)<br>[HTML](evidence/cl620136_timer_reset_69969.html) | **FAIL** `#80760` (`[1,003]`) | **FAIL** `#80760` (`[904]`) |
| **CL `621616`**<br>*(`atomic.Int32`)* | [`6a49f81edc`](https://github.com/golang/go/commit/6a49f81edc7aa8aa12e26a1a0ed8819a3e5c7b5e) | **PASS** (`[168]`) | **PASS** (`[537]`) | **PASS** (`[144]`) | **PASS** (`[32,938]`) | **PASS** (`[27,040]`) | **PASS** (`[809]`) | **PASS** (`[55]`) | **PASS** (`[99]`) | **FAIL** `#80760` (`[1,003]`)<br>[HTML](evidence/cl621616_seq_stop_stop_80760.html) | **FAIL** `#80760` (`[904]`)<br>[HTML](evidence/cl621616_seq_stop_reset_80760.html) |

> **Note for TLA+ comparison:** This repo intentionally contains **Stateright-TL artifacts only** (no pre-written TLA+ spec) so independent TLA+/TLC modeling and A/B comparisons remain clean.

---

## Native `CTL*` & Bounded History Oracle (`stateright-tl` v0.4)

- **Native nested `sr.CTLStar(...)` properties** (`make verify-ctlstar`):
  - `CTLStar_StopFalseGuaranteesDelivery`: `AG (stop_returned_false -> AF (consumed > 0 || chan_q > 0))` — **VIOLATED** on `go1.23.0`, **VERIFIED** on `CL 611496..CL 621616`.
  - `CTLStar_StopTrueNeverLeavesStale`: `AG (stop_returned_true -> AG (chan_q == 0 && consumed == 0))` — **VERIFIED** across all 5 revisions.
  - `CTLStar_NoStaleEverAfterReset`: `AG (reset_done -> AG (chan_q == 0))` — **VERIFIED** on synchronous mode, **VIOLATED** under `GODEBUG=asynctimerchan=1` negative-control mutation.
  - `CTLStar_IsSendingAlwaysDrainable`: `AG (isSending > 0 -> EF (isSending == 0))` — **VIOLATED** on `CL 611496`, `CL 617497` (`#69880`), and `CL 620136` (`#69969`) when `throw` traps `isSending == 255`; **VERIFIED** on `CL 621616`.
  - `CTLStar_AlwaysCanComplete`: `AG EF AllDone` — cross-checked against differential `sr.AlwaysReachable`.
- **Bounded client-history linearizability (`make verify-history`):**
  - Projects `cl621616/seq_stop_stop_80760` via [tools/histories.py](tools/histories.py) + [tools/seq_stop_stop_events.json](tools/seq_stop_stop_events.json) into `stateright-history` as a 1-bit linearizable register (`initial = 1`, `stop1 = write(0)`, sequential `stop2 = read()`).
  - Result: **`233` complete histories emitted (`0` pending, `0` depth-cut), `141` linearizability violations detected** (stale read of `1` after acknowledged `write(0)` — open `#80760`).
- **Audited symmetry/bisimulation check (`TestSymmetryReductionBisimulationAudit`):**
  - Audits `ticker_concurrent` (`15` reduced vs `64` unreduced states at `K=4`) and `timer_reset_concurrent` (`24` reduced vs `253` unreduced states at `K=4`) on both `both` and `CTL*` with **100% verdict agreement**.

---

## Minimal Counterexample Traces

### 1. `go1.23.0` — `#69312` Deadlock (`stop_race_69312`, 10 hops)

```text
START: when=100 seq=1 isSend=0 q=0 sent=0 cons=0 drain=0 | runner=ready@init stopper=ready@init
[01] runner:init             -> when=100 seq=1 ... | runner=ready@lock:t.mu       stopper=ready@init
[02] runner:lock:t.mu        -> when=0   seq=1 ... | runner=ready@lock:t.sendLock stopper=ready@init
[03] stopper:init            -> when=0   seq=1 ... | runner=ready@lock:t.sendLock stopper=ready@lock:t.sendLock
[04] stopper:lock:t.sendLock -> when=0   seq=1 ... | runner=ready@lock:t.sendLock stopper=ready@lock:t.mu
[05] stopper:lock:t.mu       -> when=0   seq=2 ... | runner=ready@lock:t.sendLock stopper=ready@timerchandrain
[06] runner:lock:t.sendLock  -> when=0   seq=2 ... | runner=done@done             stopper=ready@timerchandrain
[07] stopper:timerchandrain  -> when=0   seq=2 ... | runner=done@done             stopper=ready@lock:t.mu(res=false)
...
[10] stopper:lock:t.mu       -> when=0   seq=2 ... | runner=done@done             stopper=wait_chan@park:chanrecv(res=false) | DEADLOCK
```

### 2. `CL 620136` — `#69969` Follow-Up Fix Regression (`timer_reset_concurrent_69969`, 17 hops)

```text
[15] fire7_to_sendLock -> when=0   seq=8 isSend=255 q=0 ...
[16] reset7_rearm      -> when=100 seq=9 isSend=255 q=0 ...
[17] fire8_to_sendLock -> when=0   seq=9 isSend=255 q=0 ... fire8=thrown@throw:too many concurrent timer firings | THROW=too many concurrent timer firings
```

### 3. `CL 621616` (Production Go 1.24–1.27) — Open `#80760` Sequential Double-Claim (`seq_stop_stop_80760`, 10 hops)

```text
START: when=100 seq=1 isSend=0 q=0 sent=0 cons=0 drain=0 | runner=ready@init owner=ready@init
[01] runner:init             -> when=100 seq=1 isSend=0 ... | runner=ready@lock:t.mu       owner=ready@init
[02] runner:lock:t.mu        -> when=0   seq=1 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@init
[03] stop1_invoke            -> when=0   seq=1 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@lock:t.sendLock
[04] owner:lock:t.sendLock   -> when=0   seq=1 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@lock:t.mu
[05] owner:lock:t.mu         -> when=0   seq=2 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@timerchandrain
[06] stop1_return_true       -> when=0   seq=2 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@between_stop1_stop2
[07] stop2_invoke            -> when=0   seq=2 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@lock:t.sendLock
[08] owner:lock:t.sendLock   -> when=0   seq=2 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@lock:t.mu
[09] owner:lock:t.mu         -> when=0   seq=3 isSend=1 ... | runner=ready@lock:t.sendLock owner=ready@timerchandrain
[10] stop2_return_true       -> when=0   seq=3 isSend=1 ... | runner=ready@lock:t.sendLock owner=done@done | op1=true op2=true
DIAG: VIOLATION (open golang/go#80760): sequential t.Stop(); t.Stop() returned true TWICE (double-counting voided isSending > 0)
```

---

## Standalone Real-Runtime Confirmation (Zero Stateright)

[tests/repro_real_go_test.go](tests/repro_real_go_test.go) executes directly against completely unmodified Go toolchains:

```sh
# 1. Reproduces #69312 on unmodified Go 1.23.0 (FAILS in ~0.25s on both Stop and Reset):
make repro-go123

# 2. Confirms #69312 fixed on Go 1.24+ (PASSES in ~0.11s):
make repro-fixed

# 3. Reproduces OPEN golang/go#80760 on unmodified Go 1.24.10 (FAILS in ~0.04s — sequential t.Stop(); t.Stop() returns true, true!):
make repro-80760
```

---

## Verification Gate Summary (`make all`)

| Gate | Command | Result |
|---|---|---|
| Verbatim source fidelity | `make check-fidelity` | **5/5 revisions** (`6,886` lines checked, **0 logic lines changed**) |
| Race-checked Go suite (leaks, 5-rev matrix, `both` + `AG EF`, `CTL*`, symmetry audit, history oracle, negative-control mutations) | `make test` | **PASS** (`go test -race -v ./internal/...`, 0 races, 0 goroutine leaks) |
| Strict differential (`both` + `AG EF`) on `CL 621616` (8 `#69312`/`#69880`/`#69969` scenarios) | `make verify-final` | **8/8 scenarios 100% `Verified`** (`61,790` states, 0 disagreements) |
| Native `stateright-tl` v0.4 `CTL*` gate on `CL 621616` | `make verify-ctlstar` | **10/10 scenarios 100% `Verified`** |
| Bounded linearizability history oracle (`stateright-history`) | `make verify-history` | **233/233 paths checked**, independently detects **141 `#80760` linearizability violations** on `CL 621616` |
| Standalone real-runtime witnesses | `make repro-fixed` / `repro-go123` / `repro-80760` | `#69312`: FAIL on `go1.23.0`, PASS on `go1.24.10`; `#80760`: FAIL in `0.04s` on `go1.24.10` |

## Documentation & Quickstart

- **[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)** — Exact shim & trust boundary, `CTL*` / history oracle design, bisimulation audit, and TLA+ action mapping.
- **[`evidence/`](evidence/)** — Saved `SR_RECORD` JSONs (independently verified by `tools/evidence.py`) and 7 interactive HTML trace explorers.

```sh
# 1. Build Stateright v0.4 engines (@1e12dfcf3b85) into tools/bin/ (requires Rust >= 1.87 or Nix):
make engines

# 2. Run the full 5-revision x 10-scenario differential matrix:
make verify-matrix

# 3. Run the complete CI-ready verification gate:
make all
```
