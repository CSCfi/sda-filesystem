package filesystem

import (
	"sync"
)

// mountGuard keeps work that needs the lock or the session, e.g. updates, from running after the destroy
// operation, since both are destroyed after it. Such work is run with whileMounted() or onUnmount(), and
// StopMountedWork() waits for it to finish.
type mountGuard struct {
	mu      sync.Mutex
	stop    chan struct{}  // Closed in StopMountedWork(), replaced for each mount in MountFilesystem()
	running sync.WaitGroup // Work started with whileMounted() or onUnmount() that has not yet finished
}

// reset allows work to run again for a new mount. Each mount gets its own channel, so goroutines
// of a previous mount that have not yet noticed their channel being closed cannot miss the unmount.
func (g *mountGuard) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stop = make(chan struct{})
}

// unmounted returns a channel that is closed once the current mount is unmounted
func (g *mountGuard) unmounted() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.stop
}

// isUnmounted returns true if the current mount has been unmounted
func (g *mountGuard) isUnmounted() bool {
	select {
	case <-g.unmounted():
		return true
	default:
		return false
	}
}

// shutdown closes the channel of the current mount, so that no more work starts. Safe to call multiple times.
func (g *mountGuard) shutdown() {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-g.stop:
	default:
		close(g.stop)
	}
}

// enter registers work that is about to start. Returns false if the filesystem has been unmounted, in which case
// the work must not run. The check and the registration happen under the same lock as shutdown(), so that
// no work can start after StopMountedWork() has started waiting for the running work.
func (g *mountGuard) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-g.stop:
		return false
	default:
	}
	g.running.Add(1)

	return true
}

// leave marks work registered with enter() as finished
func (g *mountGuard) leave() {
	g.running.Done()
}

// whileMounted runs `fn` unless the filesystem has been unmounted, and returns whether it ran.
// StopMountedWork() waits for `fn` to return before the lock and the session are destroyed.
func (g *mountGuard) whileMounted(fn func()) bool {
	if !g.enter() {
		return false
	}
	defer g.leave()
	fn()

	return true
}

// onUnmount runs `fn` in a goroutine once the current mount is unmounted, or right away if it already has been.
// StopMountedWork() waits for `fn` to return, so `fn` can release resources tied to the mount before it is destroyed.
func (g *mountGuard) onUnmount(fn func()) {
	if !g.enter() {
		fn()

		return
	}

	unmounted := g.unmounted()
	go func() {
		defer g.leave()
		<-unmounted
		fn()
	}()
}
