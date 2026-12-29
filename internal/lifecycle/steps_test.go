package lifecycle

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunnerExecutesOnceInOrder(t *testing.T) {
	var order []string
	r := NewRunner(
		Step{Name: "first", Timeout: time.Second, Run: func(context.Context) error {
			order = append(order, "first")
			return nil
		}},
		Step{Name: "second", Timeout: time.Second, Run: func(context.Context) error {
			order = append(order, "second")
			return nil
		}},
	)
	if !reflect.DeepEqual(r.Names(), []string{"first", "second"}) {
		t.Fatalf("names=%v", r.Names())
	}
	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"first", "second"}) {
		t.Fatalf("order=%v", order)
	}
	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"first", "second"}) {
		t.Fatalf("runner executed twice: %v", order)
	}
}

func TestRunnerContinuesAfterTimeoutAndError(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	firstErr := errors.New("boom")
	var calls atomic.Int32
	r := NewRunner(
		Step{Name: "fails", Timeout: time.Second, Run: func(context.Context) error {
			calls.Add(1)
			return firstErr
		}},
		Step{Name: "times-out", Timeout: 20 * time.Millisecond, Run: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}},
		Step{Name: "runs-after", Timeout: time.Second, Run: func(context.Context) error {
			calls.Add(1)
			return nil
		}},
	)
	start := time.Now()
	err := r.Run(context.Background(), logger)
	if !errors.Is(err, firstErr) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}
