# `stateright-go-timer`

Exhaustive finite-state, temporal logic (LTL), differential (`stateright-both`), and branching-recoverability (`CTL AG EF` via `stateright-upstream`) model checking of **verbatim upstream Go 1.23 `src/runtime/time.go`** across [`golang/go#69312`](https://github.com/golang/go/issues/69312) and its two real follow-up regressions ([`#69880`](https://github.com/golang/go/issues/69880) and [`#69969`](https://github.com/golang/go/issues/69969)), powered by [`ANRGUSC/stateright-frontends`](https://github.com/ANRGUSC/stateright-frontends) (`v0.3.0`, Go frontend) and [`ANRGUSC/stateright-tl`](https://github.com/ANRGUSC/stateright-tl).

---

## Executive Summary

Go 1.23 redesigned `time.Timer` and `time.Ticker` channels to be unbuffered (`GODEBUG=asynctimerchan=0`), adding `t.sendLock` and `t.seq` to prevent stale sends after `Stop()` or `Reset()`. In **`go1.23.0`**, however, a race between `(*timer).unlockAndRun` and `(*timer).stop`/`(*timer).modify` allowed `Stop()`/`Reset()` to cancel an in-flight delivery via `t.seq++` while returning `false`—causing the classic Go idiom `if !t.Stop() { <-t.C }` to **deadlock permanently** ([`#69312`](https://github.com/golang/go/issues/69312)).

Fixing `#69312` upstream took **four sequential CLs** because the first fix (`isSending atomic.Uint8`) introduced a fatal runtime crash (`throw("too many concurrent timer firings")`) under >8 concurrent firings—first hit on tickers ([`#69880`](https://github.com/golang/go/issues/69880)), then still hit on one-shot timers with concurrent `Reset()` ([`#69969`](https://github.com/golang/go/issues/69969)) before finally being resolved by switching `isSending` to `atomic.Int32`.

By compiling **all 5 verbatim upstream `src/runtime/time.go` revisions** with **zero logic lines edited** (audited by `make check-fidelity`) atop a deterministic cooperative lock/channel seam (`internal/rtshim`), Stateright-TL deterministically reproduces **every single historical bug and intermediate fix regression**, and verifies the final fix (`CL 621616`) 100% green across safety, LTL, and `CTL AG EF` properties.

---

## 5-Revision × 6-Scenario Stateright Differential (`both`) Matrix

Every cell below was verified with `stateright-both` (differential cross-check of `stateright-tl` vs. upstream `stateright`, **0 disagreements**) plus `Model.Replay` verification. Brackets show exact explored state counts.

| Upstream Revision | Commit | `stop_race_69312`<br>*(lazy path + `CTL AG EF`)* | `stop_race_heap_69312`<br>*(P-heap path + `CTL AG EF`)* | `reset_race_69312`<br>*(Reset + no stale val)* | `stop_recv_race_3way`<br>*(3-way conservation)* | `ticker_concurrent_69880`<br>*(9 concurrent ticks)* | `timer_reset_concurrent_69969`<br>*(9 concurrent resets)* |
|---|---|---|---|---|---|---|---|
| **`go1.23.0`** | [`d0051be847`](https://github.com/golang/go/commit/d0051be847163f1bedb5a5c68f7827f40b4ef4e4) | **FAIL** `#69312` deadlock (`[489]`)<br>[HTML trace](evidence/go1230_stop_race_69312.html) | **FAIL** `#69312` deadlock (`[1,831]`)<br>[HTML trace](evidence/go1230_stop_race_heap_69312.html) | **FAIL** `#69312` false (`[144]`)<br>[HTML trace](evidence/go1230_reset_race_69312.html) | **FAIL** conservation (`[32,938]`) | PASS (`[55]`) | PASS (`[99]`) |
| **CL `611496`**<br>*(1st fix: `uint8` bitmask)* | [`2ebaff4890`](https://github.com/golang/go/commit/2ebaff4890596ed6064e2dcbbe5e68bc93bed882) | PASS (`[168]`) | PASS (`[537]`) | PASS (`[144]`) | PASS (`[32,938]`) | **FAIL** `#69880` throw (`[55]`)<br>[HTML trace](evidence/cl611496_ticker_69880.html) | **FAIL** `#69969` throw (`[99]`) |
| **CL `617497`**<br>*(2nd fix: clear bit earlier)* | [`ce60f70374`](https://github.com/golang/go/commit/ce60f70374b08e3130bd88fd314b46e45a24c6f0) | PASS (`[168]`) | PASS (`[537]`) | PASS (`[144]`) | PASS (`[32,938]`) | **FAIL** `#69880` throw (`[55]`) | **FAIL** `#69969` throw (`[99]`) |
| **CL `620136`**<br>*(3rd fix: skip tickers)* | [`48849e0866`](https://github.com/golang/go/commit/48849e0866f64a40d04a9151e44e5a73acdfc17b) | PASS (`[168]`) | PASS (`[537]`) | PASS (`[144]`) | PASS (`[32,938]`) | PASS (`[55]`) | **FAIL** `#69969` throw (`[99]`)<br>[HTML trace](evidence/cl620136_timer_reset_69969.html) |
| **CL `621616`**<br>*(final fix: `atomic.Int32`)* | [`6a49f81edc`](https://github.com/golang/go/commit/6a49f81edc7aa8aa12e26a1a0ed8819a3e5c7b5e) | **PASS** (`[168]`) | **PASS** (`[537]`) | **PASS** (`[144]`) | **PASS** (`[32,938]`) | **PASS** (`[55]`) | **PASS** (`[99]`) |

> **Note for TLA+ comparison:** This repo intentionally contains **Stateright-TL artifacts only** (no pre-written TLA+ spec) so independent TLA+/TLC modeling and A/B comparisons remain clean.

---

## Minimal Counterexample Traces

### 1. `go1.23.0` — `#69312` Deadlock (`stop_race_69312`, 10 hops, 96ms)

Stateright-TL catches both the safety violation (`NoDeadlockOnStopDrain`) and the LTL/CTL `AG EF` inescapable trap (`BothThreadsComplete`, `AlwaysCanComplete`):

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

- At step `[02]`, `unlockAndRun` sets `t.when = 0`, unlocks `t.mu`, and yields before `lock(&t.sendLock)`.
- At steps `[04]–[05]`, `t.stop()` acquires `t.sendLock` and `t.mu`, sees `t.when == 0` (`pending = false`), bumps `t.seq` from `1` to `2`, and unlocks both.
- At step `[06]`, `unlockAndRun` acquires `t.sendLock`, sees `t.seq (2) != seq (1)`, skips `sendTime`, and exits with `sent=0`.
- At steps `[07]–[10]`, `t.stop()` finds `q=0` in `timerchandrain`, returns `false`, and the caller's `<-t.C` parks forever in `park:chanrecv`.

### 2. `CL 620136` — `#69969` Follow-Up Fix Regression (`timer_reset_concurrent_69969`, 17 hops)

Even after `CL 620136` excluded tickers (`t.period == 0`), alternating `unlockAndRun` (paused before `lock(&t.sendLock)`) with `Reset(now)` accumulates bits `1 → 3 → 7 → 15 → 31 → 63 → 127 → 255` (`0xFF`) in `isSending atomic.Uint8`, crashing verbatim `runtime/time.go` on the 9th firing:

```text
[15] fire7_to_sendLock -> when=0   seq=8 isSend=255 q=0 ...
[16] reset7_rearm      -> when=100 seq=9 isSend=255 q=0 ...
[17] fire8_to_sendLock -> when=0   seq=9 isSend=255 q=0 ... fire8=thrown@throw:too many concurrent timer firings | THROW=too many concurrent timer firings
```

Switching `isSending` to `atomic.Int32` in **`CL 621616`** eliminates the crash and drains `isSending` cleanly back to `0`.

---

## Standalone Real-Runtime Confirmation (Zero Stateright)

`tests/repro_real_go_test.go` runs directly against the completely unmodified Go toolchain (`runtime.Version()`):

```sh
# Reproduces #69312 on unmodified Go 1.23.0 (FAILS in ~0.25s on both Stop and Reset):
make repro-go123

# Passes cleanly on Go 1.23.3+ / Go 1.24+:
make repro-fixed
```

---

## Verification Gate Summary (`make all`)

| Gate | Command | Result |
|---|---|---|
| Verbatim source fidelity | `make check-fidelity` | **5/5 revisions** (`6,886` lines checked, **0 logic lines changed**) |
| Race-checked Go suite (leaks, 5-rev matrix, CTL `AG EF`, negative-control mutations) | `make test` | **PASS** (`go test -race -v ./internal/...`, 0 races, 0 goroutine leaks) |
| Final fix (`CL 621616`) differential Stateright (`both`) | `make verify-final` | **6/6 scenarios 100% `Verified`** (`33,941` total states, 0 disagreements) |
| Final fix (`CL 621616`) CTL `AG EF` recoverability (`upstream`) | `make verify-ctl` | **2/2 CTL `AG EF` scenarios 100% `Verified`** |
| Standalone real-runtime witness | `make repro-fixed` / `make repro-go123` | **PASS** on `go1.24.10`; **FAIL (reproduces `#69312`)** on unmodified `go1.23.0` |

## Documentation & Quickstart

- **[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)** — Exact shim & trust boundary, stack-local state-key soundness, bisimulation argument for 9-runner scenarios, and TLA+ action mapping.
- **[`evidence/`](evidence/)** — Saved `SR_RECORD` JSONs (independently verified by `tools/evidence.py`) and interactive HTML trace explorers.

```sh
# 1. Fetch Stateright v0.3.0 engine binaries into tools/bin/:
make engines

# 2. Run the full 5-revision x 6-scenario differential matrix:
make verify-matrix

# 3. Run the complete CI-ready verification gate:
make all
```
