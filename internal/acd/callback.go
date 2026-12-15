package acd

import (
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// callbackRunner decouples caller callbacks and attempt sinks from the ACD
// actor. A slow or blocked callback can therefore delay only other
// callbacks, never queue scheduling or timeout handling.
type callbackRunner struct {
	mu     sync.Mutex
	cond   *sync.Cond
	queue  []func()
	closed bool
	wg     sync.WaitGroup
	logger *slog.Logger
}

func newCallbackRunner(workers int, logger *slog.Logger) *callbackRunner {
	if workers <= 0 {
		workers = 1
	}
	r := &callbackRunner{logger: logger}
	r.cond = sync.NewCond(&r.mu)
	r.wg.Add(workers)
	for i := 0; i < workers; i++ {
		go r.runWorker()
	}
	return r
}

func (r *callbackRunner) runWorker() {
	defer r.wg.Done()
	for {
		r.mu.Lock()
		for len(r.queue) == 0 && !r.closed {
			r.cond.Wait()
		}
		if len(r.queue) == 0 && r.closed {
			r.mu.Unlock()
			return
		}
		fn := r.queue[0]
		r.queue[0] = nil
		r.queue = r.queue[1:]
		if len(r.queue) == 0 {
			r.queue = nil
		}
		r.mu.Unlock()
		r.invoke(fn)
	}
}

func (r *callbackRunner) invoke(fn func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if r.logger != nil {
				r.logger.Error("queue callback panicked",
					"panic", recovered, "stack", string(debug.Stack()))
			}
		}
	}()
	fn()
}

// submit never blocks. Callbacks queued before close always run.
func (r *callbackRunner) submit(fn func()) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	if !r.closed {
		r.queue = append(r.queue, fn)
		r.cond.Signal()
	}
	r.mu.Unlock()
}

func (r *callbackRunner) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.closed = true
	r.cond.Broadcast()
	r.mu.Unlock()
}

// wait reports whether all workers exited before the timeout.
func (r *callbackRunner) wait(timeout time.Duration) bool {
	if r == nil {
		return true
	}
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
