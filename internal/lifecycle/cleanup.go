package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Cleanup is one resource release step.
type Cleanup struct {
	Name    string
	Timeout time.Duration
	Run     func(context.Context) error
}

// Cleanups collects resource cleanup functions and runs them in reverse
// registration order. It is intended for partial-initialization unwinding.
type Cleanups struct {
	mu    sync.Mutex
	items []Cleanup
}

// Add registers one cleanup step. A non-positive timeout uses the parent
// context deadline without adding a new timeout.
func (c *Cleanups) Add(name string, timeout time.Duration, fn func(context.Context) error) {
	if c == nil || fn == nil {
		return
	}
	c.mu.Lock()
	c.items = append(c.items, Cleanup{Name: name, Timeout: timeout, Run: fn})
	c.mu.Unlock()
}

// Len reports the number of registered cleanup steps.
func (c *Cleanups) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

// Clear discards all registered cleanup steps after ownership transfer.
func (c *Cleanups) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.items = nil
	c.mu.Unlock()
}

// Unwind runs registered cleanups in reverse order and returns all errors
// joined. Every step receives an independent timeout derived from ctx, and a
// failure never skips the remaining cleanups. Calling Unwind more than once
// only executes the steps remaining at the time of the first call.
func (c *Cleanups) Unwind(ctx context.Context, logger *slog.Logger) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	items := c.items
	c.items = nil
	c.mu.Unlock()
	if len(items) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Run == nil {
			continue
		}
		runCtx := ctx
		var cancel context.CancelFunc
		if item.Timeout > 0 {
			runCtx, cancel = context.WithTimeout(ctx, item.Timeout)
		}
		err := item.Run(runCtx)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			errs = append(errs, err)
			if logger != nil {
				logger.Warn("lifecycle cleanup failed", "name", item.Name, "error", err)
			}
		}
	}
	return errors.Join(errs...)
}
