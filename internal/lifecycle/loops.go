package lifecycle

import (
	"sync"
	"time"
)

// LoopGroup tracks background goroutines for bounded shutdown waits. The zero
// value is ready to use. Callers must add all loops before calling Wait to
// observe a stable shutdown boundary.
type LoopGroup struct {
	mu     sync.Mutex
	active int
	idle   chan struct{}
}

func (g *LoopGroup) ensureIdleLocked() {
	if g.idle == nil {
		g.idle = make(chan struct{})
		if g.active == 0 {
			close(g.idle)
		}
	}
}

// Go runs fn in a tracked goroutine.
func (g *LoopGroup) Go(fn func()) {
	if g == nil || fn == nil {
		return
	}
	g.mu.Lock()
	g.ensureIdleLocked()
	if g.active == 0 {
		g.idle = make(chan struct{})
	}
	g.active++
	g.mu.Unlock()
	go func() {
		defer func() {
			g.mu.Lock()
			g.active--
			if g.active == 0 && g.idle != nil {
				close(g.idle)
			}
			g.mu.Unlock()
		}()
		fn()
	}()
}

// Active reports the number of tracked goroutines still running.
func (g *LoopGroup) Active() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active
}

// Wait waits up to timeout for all tracked goroutines to exit. A non-positive
// timeout only checks the current state. It returns true when the group is
// idle.
func (g *LoopGroup) Wait(timeout time.Duration) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	g.ensureIdleLocked()
	idle := g.idle
	g.mu.Unlock()
	select {
	case <-idle:
		return true
	default:
	}
	if timeout <= 0 {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}
