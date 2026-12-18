# Upstream Go Runtime Tracking & Draft Communications

This document tracks upstream `golang/go` issues verified by `stateright-go-timer` and provides ready-to-post review feedback for the open [`#80760`](https://github.com/golang/go/issues/80760) / [`#80762`](https://github.com/golang/go/pull/80762) / Gerrit [`CL 811520`](https://go.dev/cl/811520) fix.

---

## Tracking Table

| Upstream Issue / CL | Status | Scope | Our Harness Verdict | Outreach Action |
|---|---|---|---|---|
| [`golang/go#69312`](https://github.com/golang/go/issues/69312) | Closed (Go 1.23.2 / 1.24) | `Stop`/`Reset` returns `false` while cancelling `unlockAndRun` → deadlock | Reproduced on `go1.23.0`; fixed in `CL 611496`+ | None (historical) |
| [`golang/go#69880`](https://github.com/golang/go/issues/69880) | Closed (Go 1.23.3 / 1.24) | `Ticker` >8 concurrent firings crash (`uint8 isSending`) | Reproduced on `CL 611496`, `CL 617497`; fixed in `CL 620136`+ | None (historical) |
| [`golang/go#69969`](https://github.com/golang/go/issues/69969) | Closed (Go 1.23.3 / 1.24) | `Timer` `Reset` >8 concurrent firings crash (`uint8 isSending`) | Reproduced on `CL 611496`–`CL 620136`; fixed in `CL 621616` | None (historical) |
| [`golang/go#80760`](https://github.com/golang/go/issues/80760) | **Open** (Milestone Go 1.28) | Sequential `Stop(); Stop()` / `Stop(); Reset()` returns `true, true` | Reproduced on `CL 611496`–`CL 621616` & live `go1.24.10` (`0.04s`) | **Posted** ([comment](https://github.com/golang/go/issues/80760#issuecomment-7856586565), 2026-12-19) |
| [`CL 811520`](https://go-review.googlesource.com/c/go/+/811520) / PR [`#80762`](https://github.com/golang/go/pull/80762) | **Open** (`LUCI-TryBot+1`) | Proposed `sendSeq uintptr` fix for `#80760` | Fixes 1-firing `#80760`, **FAILS** 2-firing `Reset(now); <-t.C; Stop()/Reset()` | Review comment posted on [`#80760`](https://github.com/golang/go/issues/80760#issuecomment-7856586565); optional short pointer on CL/PR |
| Proposed [`patches/cl811520_cas_fix.patch`](../patches/cl811520_cas_fix.patch) | Candidate refinement | `sendSeq atomic.Uintptr` + `CompareAndSwap(seq, 0)` on commit | **PASSES 12/12 scenarios** (`both` + `AG EF` + `CTL*` + `stateright-history` 0/233 violations) | Shared in [`#80760`](https://github.com/golang/go/issues/80760#issuecomment-7856586565) |

---

## Posted Comment on `golang/go#80760`

> **Posted 2026-12-19:** [`https://github.com/golang/go/issues/80760#issuecomment-7856586565`](https://github.com/golang/go/issues/80760#issuecomment-7856586565)

```markdown
Thanks @h2zi for tracking down this root cause and putting up CL 811520!

We ran exhaustive concurrency model checking (using [Stateright-TL](https://github.com/electronjoe/stateright-go-timer) executing verbatim `src/runtime/time.go` under deterministic lock interleavings) against `CL 811520` (`5141137119`). It cleanly fixes the single-firing `Stop(); Stop()` and `Stop(); Reset()` cases, **but we found a remaining 2-firing edge case in `CL 811520` where `Reset()` or `Stop()` still falsely returns `true` right after a timer value has already been delivered and received from `<-t.C`.**

### Counterexample on `CL 811520` (single sequential owner goroutine)

Consider a single owner goroutine calling `t.Reset(0)` → `<-t.C` → `t.Reset(1*time.Hour)` (or `t.Stop()`) on a one-shot timer while a previous firing (`fire1`) is descheduled between `t.unlock()` and `lock(&t.sendLock)`:

1. **`fire1` (`unlockAndRun`, `seq = 1`)**: holds `t.mu`, sets `t.when = 0`, increments `t.isSending` (`0 → 1`), records `t.sendSeq = 1`, releases `t.mu`, and is **descheduled before `lock(&t.sendLock)`**.
2. **`owner` calls `t.Reset(0)`**: acquires `t.sendLock` and `t.mu`, sees `isSending == 1 > 0 && sendSeq == t.seq (1)` → returns `true`, increments `t.seq` (`1 → 2`), sets `t.when = now`, and releases both locks. (`fire1` is still paused, so `isSending` remains `1`.)
3. **`owner` calls `<-t.C`**: `chanrecv` invokes `t.maybeRunChan()` → `unlockAndRun(now)` for gen-2 (`seq = 2`):
   - Under `t.mu`: sets `t.when = 0`, increments `t.isSending` (`1 → 2`), sets **`t.sendSeq = 2`**, releases `t.mu`.
   - Under `t.sendLock` (free because `fire1` hasn't acquired it yet): decrements `t.isSending` (`2 → 1` — **still `> 0` because of paused `fire1`**), sees `t.seq == seq (2)`, delivers gen-2 to `t.C`, releases `t.sendLock`. **`t.sendSeq` remains `2`.**
   - `chanrecv` reads and returns gen-2's value from `t.C` (`qcount = 0`).
4. **`owner` immediately calls `t.Reset(1*time.Hour)` (or `t.Stop()`)**:
   - Acquires `t.sendLock` and `t.mu`.
   - Evaluates `oldPeriod == 0 && t.isSending.Load() > 0 && t.sendSeq == t.seq`:
     - `t.isSending.Load()` is `1 > 0` (from the stale, already-voided `fire1`), AND
     - `t.sendSeq` is `2 == t.seq` (from gen-2, which was **already delivered and received**!).
   - **`Reset()` / `Stop()` falsely returns `true` right after `<-t.C` already delivered gen-2.**

### Minimal Fix (3 lines on top of `CL 811520`)

The underlying issue is that `t.isSending` aggregates across all generations while `t.sendSeq` is never cleared when the current generation commits under `t.sendLock`.

Making `sendSeq` an `atomic.Uintptr` (zero extra struct size vs. `uintptr`) and clearing it via `CompareAndSwap(seq, 0)` under `t.sendLock` closes the gap without allowing an older paused firing (`seq = 1`) to clobber a newer generation (`seq = 2`):

```diff
--- a/src/runtime/time.go
+++ b/src/runtime/time.go
@@ -131,7 +131,9 @@ type timer struct {
-	// sendSeq is accessed only while holding t.mu.
-	sendSeq uintptr
+	// sendSeq is stored under t.mu in unlockAndRun, cleared via
+	// CompareAndSwap(seq, 0) under t.sendLock when that firing commits,
+	// and read under both t.mu and t.sendLock in stop/modify.
+	sendSeq atomic.Uintptr
 }
...
 	if t.isChan {
-		if t.period == 0 && t.isSending.Load() > 0 && t.sendSeq == t.seq {
+		if t.period == 0 && t.isSending.Load() > 0 && t.sendSeq.Load() == t.seq {
 			pending = true
 		}
 		t.seq++
+		if t.seq == 0 {
+			t.seq = 1
+		}
 	}
... (same in modify() with oldPeriod == 0) ...
 	if t.isChan && t.period == 0 {
 		if t.isSending.Add(1) < 0 {
 			throw("too many concurrent timer firings")
 		}
-		t.sendSeq = seq
+		t.sendSeq.Store(seq)
 	}
...
 		if t.period == 0 {
 			if t.isSending.Add(-1) < 0 {
 				throw("mismatched isSending updates")
 			}
+			t.sendSeq.CompareAndSwap(seq, 0)
 		}
```

*(Note: Because `t.seq` starts at `1` for channel timers and skips `0` on wrap-around, `t.sendSeq.Load() == t.seq` alone already implies an uncommitted current-generation firing—so if maintainers prefer, `sendSeq atomic.Uintptr` could even replace `isSending` rather than sitting alongside it.)*

### Verification

We checked both `CL 811520` and the `CompareAndSwap(seq, 0)` refinement across all 12 concurrency scenarios in [`electronjoe/stateright-go-timer`](https://github.com/electronjoe/stateright-go-timer) (`#69312` lazy & heap paths, 3-way `Stop`/`Reset`+`Recv`, `#69880`, `#69969`, `#80760` sequential `Stop`/`Reset` + linearizability history oracle, and the 2-firing post-receive scenario above):

- **`CL 811520`**: fails `cl811520_multifire_stop_after_recv` (5,048 states) and `cl811520_multifire_reset_after_recv` (4,517 states) in 13 hops.
- **`CL 811520` + `CompareAndSwap(seq, 0)`**: passes **12/12 scenarios** (including differential `stateright-tl` vs upstream `stateright`, `CTL*`, and 233/233 linearizable `stateright-history` paths with 0 violations).

Interactive HTML counterexample trace for `CL 811520` is here: `evidence/cl811520_multifire_reset_after_recv.html`.
```

---

## Optional Short Cross-Link for Gerrit `CL 811520` / PR `#80762`

- **Gerrit CL:** [`https://go-review.googlesource.com/c/go/+/811520`](https://go-review.googlesource.com/c/go/+/811520)
- **GitHub PR mirror (auto-mirrored to Gerrit by GopherBot):** [`https://github.com/golang/go/pull/80762`](https://github.com/golang/go/pull/80762)

```markdown
Left a review note on https://github.com/golang/go/issues/80760#issuecomment-7856586565 with a 2-firing counterexample against Patch Set 1 (`Reset(0); <-t.C; Reset(1*Hour)` with a paused prior `unlockAndRun` still holding `isSending > 0` while `sendSeq == t.seq` was never cleared on commit) and a 3-line `atomic.Uintptr` + `CompareAndSwap(seq, 0)` fix verified via Stateright-TL.
```
