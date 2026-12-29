package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Step is one ordered shutdown action.
type Step struct {
	Name    string
	Timeout time.Duration
	// Warn is the operator-facing warning message used when Run fails. When
	// empty, a generic message including Name is logged.
	Warn string
	Run  func(context.Context) error
}

// Runner executes an ordered list of Steps at most once. Each step receives a
// timeout derived from the parent context, and a failing step never skips the
// remaining steps.
type Runner struct {
	mu    sync.Mutex
	steps []Step
	run   bool
}

func NewRunner(steps ...Step) *Runner {
	r := &Runner{}
	for _, step := range steps {
		r.Add(step)
	}
	return r
}

func (r *Runner) Add(step Step) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.steps = append(r.steps, step)
	r.mu.Unlock()
}

func (r *Runner) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.steps)
}

// Names returns the configured step names in execution order.
func (r *Runner) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.steps))
	for _, step := range r.steps {
		names = append(names, step.Name)
	}
	return names
}

// Run executes the configured steps once and returns all step errors joined.
// Subsequent calls are no-ops.
func (r *Runner) Run(ctx context.Context, logger *slog.Logger) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.run {
		r.mu.Unlock()
		return nil
	}
	r.run = true
	steps := append([]Step(nil), r.steps...)
	r.mu.Unlock()
	if len(steps) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	for _, step := range steps {
		if step.Run == nil {
			continue
		}
		runCtx := ctx
		var cancel context.CancelFunc
		if step.Timeout > 0 {
			runCtx, cancel = context.WithTimeout(ctx, step.Timeout)
		}
		err := step.Run(runCtx)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			errs = append(errs, err)
			if logger != nil {
				message := step.Warn
				if message == "" {
					message = "lifecycle step failed"
				}
				logger.Warn(message, "step", step.Name, "error", err)
			}
		}
	}
	return errors.Join(errs...)
}
