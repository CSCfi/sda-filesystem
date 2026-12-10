package filesystem

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestWhileMounted_ConcurrentStop(t *testing.T) {
	g := &mountGuard{stop: make(chan struct{})}

	var stopReturned atomic.Bool
	var late atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			g.whileMounted(func() {
				if stopReturned.Load() {
					late.Add(1)
				}
			})
		})
	}

	// Like StopMountedWork()
	g.shutdown()
	g.running.Wait()
	stopReturned.Store(true)
	wg.Wait()

	if n := late.Load(); n > 0 {
		t.Errorf("%d call(s) ran after the guard was shut down", n)
	}
	if g.whileMounted(func() { t.Error("Function should not run after shutdown") }) {
		t.Error("whileMounted() should return false after shutdown")
	}
}
