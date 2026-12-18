# `stateright-go-timer`

Exhaustive finite-state, temporal logic (LTL), differential `CTL AG EF` (`stateright-both`), native nested `CTL*` (`sr.CTLStar`), audited bisimulation/symmetry reduction, and bounded client-history linearizability checking (`stateright-history`) of **verbatim Go `src/runtime/time.go`** across **7 revisions**—covering [`golang/go#69312`](https://github.com/golang/go/issues/69312), its two follow-up crash regressions ([`#69880`](https://github.com/golang/go/issues/69880), [`#69969`](https://github.com/golang/go/issues/69969)), the **still-open Go 1.24–1.27 bug [`golang/go#80760`](https://github.com/golang/go/issues/80760)**, a **newly discovered 2-firing bug in pending upstream Gerrit [`CL 811520`](https://go.dev/cl/811520) (PR [`#80762`](https://github.com/golang/go/pull/80762))**, and a verified 3-line `atomic.Uintptr` + `CompareAndSwap` refinement ([`patches/cl811520_cas_fix.patch`](patches/cl811520_cas_fix.patch))—powered by [`ANRGUSC/stateright-frontends`](https://github.com/ANRGUSC/stateright-frontends) (`main` @ [`1e12dfcf3b`](https://github.com/ANRGUSC/stateright-frontends/commit/1e12dfcf3b85)) and [`ANRGUSC/stateright-tl`](https://github.com/ANRGUSC/stateright-tl) (`v0.4`).

---

## Executive Summary: Five Bugs in One State Machine

Go 1.23 redesigned `time.Timer` and `time.Ticker` channels to be unbuffered (`GODEBUG=asynctimerchan=0`), adding `t.sendLock` and `t.seq` to prevent stale sends after `Stop()` or `Reset()`. Running Stateright-TL directly on verbatim `src/runtime/time.go` reproduces **all four historical/open upstream issues AND catches a previously unnoticed 2-firing bug in the pending upstream fix `CL 811520`**:

1. **`#69312` (`go1.23.0`)**: `Stop()`/`Reset()` cancels a racing `unlockAndRun` via `t.seq++` yet returns `false` → `if !t.Stop() { <-t.C }` deadlocks permanently.
2. **`#69880` (`CL 611496`, `CL 617497`)**: The first `#69312` fix (`isSending atomic.Uint8`) crashes with `throw("too many concurrent timer firings")` under >8 concurrent `Ticker` firings.
3. **`#69969` (`CL 611496`, `CL 617497`, `CL 620136`)**: Skipping tickers in `CL 620136` still left one-shot `Timer`s crashing with `throw("too many concurrent timer firings")` under >8 concurrent `Reset` + `unlockAndRun` firings—fixed by `atomic.Int32` in `CL 621616`.
4. **Open [`#80760`](https://github.com/golang/go/issues/80760) (`CL 611496`–`CL 621616`, still unfixed in Go 1.24–1.27, milestone Go 1.28)**: `t.stop()`/`t.modify()` check `t.isSending.Load() > 0` without checking whether an earlier `Stop()`/`Reset()` already voided that send → sequential `t.Stop(); t.Stop()` or `t.Stop(); t.Reset(d)` returns **`true, true`** (flagged on **141/233 histories** by `stateright-history` and reproduced in **0.04s** on unmodified `go1.24.10` via `make repro-80760`).
5. **Unreported 2-firing bug in pending [`CL 811520`](https://go.dev/cl/811520) / PR [`#80762`](https://github.com/golang/go/pull/80762) (`LUCI-TryBot+1`)**: `CL 811520` adds a plain `t.sendSeq uintptr` stored under `t.mu` in `unlockAndRun`, which fixes single-firing `#80760`—**but never clears `t.sendSeq` when a firing commits under `t.sendLock`**. If a paused prior firing (`fire1`) keeps `t.isSending == 1 > 0` while a single sequential owner runs `t.Reset(now); <-t.C; t.Reset(future)` (or `t.Stop()`), gen-2 commits with `t.sendSeq == t.seq == 2` and delivers to `<-t.C`, yet the subsequent `Reset()`/`Stop()` still sees `isSending > 0 && sendSeq == t.seq` and **falsely returns `true` right after `<-t.C` returned** (13-hop counterexample)!
6. **Verified Fix (`cl811520cas`, [`patches/cl811520_cas_fix.patch`](patches/cl811520_cas_fix.patch))**: Making `sendSeq` an `atomic.Uintptr` cleared via `t.sendSeq.CompareAndSwap(seq, 0)` under `t.sendLock` (plus skipping `t.seq == 0` on wrap) is the **only revision that passes all 12/12 Stateright scenarios (`73,262` states, `both` + `AG EF` + `CTL*`) AND achieves 233/233 linearizable paths (`0` violations) on `stateright-history`**.

> Upstream tracking & posted review comment ([`golang/go#80760#issuecomment-7856586565`](https://github.com/golang/go/issues/80760#issuecomment-7856586565)): **[`docs/UPSTREAM_SUBMISSIONS.md`](docs/UPSTREAM_SUBMISSIONS.md)**

---

## 7-Revision × 12-Scenario Stateright Differential (`both` + `AG EF`) Matrix

Every cell below was verified with `stateright-both` (`stateright-tl` v0.4 vs. upstream `stateright`, **0 disagreements**, including differential `CTL AG EF` `AlwaysReachable`) plus `Model.Replay`.

| Revision | Ref | `stop_race_69312` | `stop_race_heap_69312` | `reset_race_69312` | `stop_recv_race_3way` | `reset_recv_race_3way` | `select_unblock_heap_race` | `ticker_concurrent_69880` | `timer_reset_concurrent_69969` | `seq_stop_stop_80760`<br>*(+ `history`)* | `seq_stop_reset_80760` | `cl811520_multifire_stop_after_recv` | `cl811520_multifire_reset_after_recv` |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| **`go1.23.0`** | [`d0051be847`](https://github.com/golang/go/commit/d0051be847163f1bedb5a5c68f7827f40b4ef4e4) | **FAIL** `#69312`<br>[HTML](evidence/go1230_stop_race_69312.html) | **FAIL** `#69312`<br>[HTML](evidence/go1230_stop_race_heap_69312.html) | **FAIL** `#69312`<br>[HTML](evidence/go1230_reset_race_69312.html) | **FAIL** | **FAIL** | **FAIL** `#69312` | PASS | PASS | **FAIL** `#69312` | **FAIL** `#69312` | PASS* | PASS* |
| **CL `611496`** | [`2ebaff4890`](https://github.com/golang/go/commit/2ebaff4890596ed6064e2dcbbe5e68bc93bed882) | PASS | PASS | PASS | PASS | PASS | PASS | **FAIL** `#69880`<br>[HTML](evidence/cl611496_ticker_69880.html) | **FAIL** `#69969` | **FAIL** `#80760` | **FAIL** `#80760` | **FAIL** | **FAIL** |
| **CL `617497`** | [`ce60f70374`](https://github.com/golang/go/commit/ce60f70374b08e3130bd88fd314b46e45a24c6f0) | PASS | PASS | PASS | PASS | PASS | PASS | **FAIL** `#69880` | **FAIL** `#69969` | **FAIL** `#80760` | **FAIL** `#80760` | **FAIL** | **FAIL** |
| **CL `620136`** | [`48849e0866`](https://github.com/golang/go/commit/48849e0866f64a40d04a9151e44e5a73acdfc17b) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | **FAIL** `#69969`<br>[HTML](evidence/cl620136_timer_reset_69969.html) | **FAIL** `#80760` | **FAIL** `#80760` | **FAIL** | **FAIL** |
| **CL `621616`**<br>*(Go 1.24–1.27)* | [`6a49f81edc`](https://github.com/golang/go/commit/6a49f81edc7aa8aa12e26a1a0ed8819a3e5c7b5e) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | PASS | **FAIL** `#80760`<br>[HTML](evidence/cl621616_seq_stop_stop_80760.html) | **FAIL** `#80760`<br>[HTML](evidence/cl621616_seq_stop_reset_80760.html) | **FAIL** | **FAIL** |
| **CL `811520`**<br>*(pending PR `#80762`)* | [`CL 811520`](https://go.dev/cl/811520) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | PASS | **PASS** | **PASS** | **FAIL** *(new bug!)*<br>[HTML](evidence/cl811520_multifire_stop_after_recv.html) | **FAIL** *(new bug!)*<br>[HTML](evidence/cl811520_multifire_reset_after_recv.html) |
| **`cl811520cas`**<br>*(proposed fix)* | [patch](patches/cl811520_cas_fix.patch) | **PASS** `[168]` | **PASS** `[537]` | **PASS** `[144]` | **PASS** `[32,938]` | **PASS** `[27,040]` | **PASS** `[809]` | **PASS** `[55]` | **PASS** `[99]` | **PASS** `[1,003]`<br>*(0/233 hist)* | **PASS** `[904]` | **PASS** `[5,048]` | **PASS** `[4,517]` |

*\*`go1.23.0` has no `isSending` field so it does not falsely return `true` after receive, though it fails `#69312` on `Reset`/`Stop`.*

> **Note for TLA+ comparison:** This repo intentionally contains **Stateright-TL artifacts only** (no pre-written TLA+ spec) so independent TLA+/TLC modeling and A/B comparisons remain clean.

---

## Minimal Counterexample: Pending Gerrit `CL 811520` (`cl811520_multifire_reset_after_recv`, 13 hops)

```text
START: when=100 seq=1 isSend=0 q=0 sent=0 cons=0 drain=0 | fire1=ready@init owner=ready@init
[01] fire1:init        -> when=100 seq=1 isSend=0 q=0 sent=0 cons=0 | fire1=ready@lock:t.mu       owner=ready@init
[02] fire1:lock:t.mu   -> when=0   seq=1 isSend=1 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@init
[03] owner:init        -> when=0   seq=1 isSend=1 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@lock:t.sendLock
[04] owner:lock:send   -> when=0   seq=1 isSend=1 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@lock:t.mu
[05] owner:lock:t.mu   -> when=100 seq=2 isSend=1 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@timerchandrain  (Reset(100) arms gen-2)
[06] owner:drain       -> when=100 seq=2 isSend=1 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@lock:t.mu      (<-t.C calls maybeRunChan)
[07] owner:lock:t.mu   -> when=0   seq=2 isSend=2 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@lock:t.sendLock (gen-2 sets sendSeq=2)
[08] owner:lock:send   -> when=0   seq=2 isSend=1 q=0 sent=0 cons=0 | fire1=ready@lock:t.sendLock owner=ready@lock:c.lock    (isSend 2->1; sendSeq stays 2!)
[09] owner:lock:c.lock -> when=0   seq=2 isSend=1 q=1 sent=1 cons=0 | fire1=ready@lock:t.sendLock owner=ready@lock:c.lock    (gen-2 delivers to t.C)
[10] owner:lock:c.lock -> when=0   seq=2 isSend=1 q=0 sent=1 cons=1 | fire1=ready@lock:t.sendLock owner=ready@lock:t.sendLock (owner receives <-t.C!)
[11] owner:lock:send   -> when=0   seq=2 isSend=1 q=0 sent=1 cons=1 | fire1=ready@lock:t.sendLock owner=ready@lock:t.mu      (Reset(500) after recv)
[12] owner:lock:t.mu   -> when=500 seq=3 isSend=1 q=0 sent=1 cons=1 | fire1=ready@lock:t.sendLock owner=ready@timerchandrain  (isSend==1 && sendSeq==2==seq!)
[13] owner:drain       -> when=500 seq=3 isSend=1 q=0 sent=1 cons=1 | fire1=ready@lock:t.sendLock owner=done@done | op2=true
DIAG: VIOLATION (pending CL 811520 bug): Reset(500) returned TRUE right after gen-2 was delivered and received via <-t.C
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
| Verbatim source fidelity | `make check-fidelity` | **7/7 revisions** (`9,687` lines checked, **0 logic lines changed**) |
| Race-checked Go suite (leaks, 7-rev matrix, `both` + `AG EF`, `CTL*`, symmetry audit, history oracle, negative-control mutations) | `make test` | **PASS** (`go test -race -v ./internal/...`, 0 races, 0 goroutine leaks) |
| Strict differential (`both` + `AG EF`) + `CTL*` on proposed `cl811520cas` | `make verify-cas-fix` | **12/12 scenarios 100% `Verified`** (`73,262` states, 0 disagreements) |
| Bounded linearizability history oracle (`stateright-history`) | `make verify-history` | `cl621616`: **141/233 violations** (`#80760`); `cl811520cas`: **0/233 violations (100% linearizable)** |
| Standalone real-runtime witnesses | `make repro-fixed` / `repro-go123` / `repro-80760` | `#69312`: FAIL on `go1.23.0`, PASS on `go1.24.10`; `#80760`: FAIL in `0.04s` on `go1.24.10` |

## Documentation & Quickstart

- **[`docs/UPSTREAM_SUBMISSIONS.md`](docs/UPSTREAM_SUBMISSIONS.md)** — Upstream tracking table and ready-to-post review comment for `golang/go#80760` / `CL 811520`.
- **[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)** — Exact shim & trust boundary, `CTL*` / history oracle design, bisimulation audit, and TLA+ action mapping.
- **[`patches/`](patches/)** — Verbatim Gerrit `CL 811520` patch (`cl811520_upstream.patch`) and our 3-line `CompareAndSwap` refinement (`cl811520_cas_fix.patch`).
- **[`evidence/`](evidence/)** — Saved `SR_RECORD` JSONs (verified by `tools/evidence.py`) and 9 interactive HTML trace explorers.

```sh
# 1. Build Stateright v0.4 engines (@1e12dfcf3b85) into tools/bin/ (requires Rust >= 1.87 or Nix):
make engines

# 2. Run the complete CI-ready verification gate (fidelity + race tests + both + CTL* + history oracle + real Go):
make all
```
