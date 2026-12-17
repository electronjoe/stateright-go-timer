package tests

import (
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
//	GOTOOLCHAIN=go1.23.0 go test -v -run TestRealRuntime ./tests/...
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
