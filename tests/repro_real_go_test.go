package tests

import (
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRealRuntimeStop69312 reproduces golang/go#69312 directly against the real
// Go runtime (zero Stateright, zero shims).
//
// Run under unmodified Go 1.23.0:
//
//	GOTOOLCHAIN=go1.23.0 go test -v -run TestRealRuntimeStop69312 ./tests/...
//
// On go1.23.0, this fails quickly when Stop() races with timer delivery and
// returns false even though no value is ever delivered on timer.C.
// On go1.23.3+ / go1.24+, this passes cleanly.
func TestRealRuntimeStop69312(t *testing.T) {
	runStopOrResetRace(t, true)
}

// TestRealRuntimeReset69312 reproduces golang/go#69312 for Timer.Reset directly
// against the real Go runtime.
func TestRealRuntimeReset69312(t *testing.T) {
	runStopOrResetRace(t, false)
}

func runStopOrResetRace(t *testing.T, useStop bool) {
	t.Helper()
	t.Logf("Go runtime version: %s (%s/%s, GOMAXPROCS=%d)", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))

	stopOrReset := func(tm *time.Timer) bool {
		if useStop {
			return tm.Stop()
		}
		return tm.Reset(time.Hour)
	}

	const workers = 128
	const iters = 800

	start := make(chan struct{})
	var deadlocks atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()
			<-start
			for range iters {
				if deadlocks.Load() > 0 {
					return
				}
				t1 := time.NewTimer(100 * time.Microsecond)
				t2 := time.NewTimer(100 * time.Microsecond)
				var other *time.Timer
				select {
				case <-t1.C:
					other = t2
				case <-t2.C:
					other = t1
				}
				if !stopOrReset(other) {
					// Go 1.23 contract: if Stop/Reset returned false and nobody read other.C,
					// a value MUST be readable from other.C without blocking indefinitely.
					guard := time.NewTimer(150 * time.Millisecond)
					select {
					case <-other.C:
						guard.Stop()
					case <-guard.C:
						deadlocks.Add(1)
						return
					}
				}
			}
		}()
	}

	close(start)
	wg.Wait()

	op := "Stop"
	if !useStop {
		op = "Reset"
	}
	if n := deadlocks.Load(); n > 0 {
		t.Fatalf("REPRODUCED golang/go#69312 on %s: %s() returned false while cancelling delivery (%d worker(s) deadlocked waiting on <-timer.C)", runtime.Version(), op, n)
	}
}

// TestRealRuntimeSeqStopReset80760 reproduces open upstream bug golang/go#80760
// directly on unmodified Go 1.24+ (where #69312 was fixed via CL 621616, yet
// sequential `t.Stop(); t.Stop()` / `t.Stop(); t.Reset(d)` still double-counts
// an already-voided in-flight send because `isSending > 0` remains positive).
//
// Gated behind RUN_REPRO_80760=1 (invoked via `make repro-80760`) so normal
// `go test ./tests/...` on Go 1.24 passes cleanly as the #69312 fixed gate.
func TestRealRuntimeSeqStopReset80760(t *testing.T) {
	if os.Getenv("RUN_REPRO_80760") == "" {
		t.Skip("set RUN_REPRO_80760=1 (or run `make repro-80760`) to reproduce open golang/go#80760 on Go 1.24+")
	}
	t.Logf("Go runtime version: %s (%s/%s, GOMAXPROCS=%d)", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))

	const workers = 64
	const maxDuration = 5 * time.Second
	deadline := time.Now().Add(maxDuration)

	var hits atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) && hits.Load() == 0 {
				t1 := time.NewTimer(50 * time.Microsecond)
				t2 := time.NewTimer(50 * time.Microsecond)
				var other *time.Timer
				select {
				case <-t1.C:
					other = t2
				case <-t2.C:
					other = t1
				}
				// Strictly sequential single-owner calls: Stop() followed by Stop().
				// If the first Stop() already stopped the timer (returned true),
				// the second Stop() MUST return false.
				ok1 := other.Stop()
				ok2 := other.Stop()
				if ok1 && ok2 {
					hits.Add(1)
					return
				}
			}
		}()
	}
	wg.Wait()

	if n := hits.Load(); n > 0 {
		t.Fatalf("REPRODUCED open golang/go#80760 on %s: sequential t.Stop(); t.Stop() returned true TWICE (%d hit(s))", runtime.Version(), n)
	}
	t.Logf("no #80760 hit within %v (race window is narrow under real wall-clock scheduling; Stateright-TL hits it deterministically in 10 hops)", maxDuration)
}
