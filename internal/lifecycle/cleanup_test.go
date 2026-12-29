package lifecycle

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestCleanupsUnwindReverseOrderAndClear(t *testing.T) {
	var order []string
	c := &Cleanups{}
	c.Add("first", time.Second, func(context.Context) error {
		order = append(order, "first")
		return nil
	})
	c.Add("second", time.Second, func(context.Context) error {
		order = append(order, "second")
		return nil
	})
	if c.Len() != 2 {
		t.Fatalf("Len=%d", c.Len())
	}
	if err := c.Unwind(context.Background(), nil); err != nil {
		t.Fatalf("unwind: %v", err)
	}
	if len(order) != 2 || order[0] != "second" || order[1] != "first" {
		t.Fatalf("order=%v", order)
	}
	if c.Len() != 0 {
		t.Fatalf("Len after unwind=%d", c.Len())
	}
	if err := c.Unwind(context.Background(), nil); err != nil {
		t.Fatalf("second unwind: %v", err)
	}
	if len(order) != 2 {
		t.Fatalf("cleanup ran twice: %v", order)
	}
}

func TestCleanupsContinueAfterErrors(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	firstErr := errors.New("first failed")
	secondErr := errors.New("second failed")
	var calls int
	c := &Cleanups{}
	c.Add("last-ok", time.Second, func(context.Context) error {
		calls++
		return nil
	})
	c.Add("second-fail", time.Second, func(context.Context) error {
		calls++
		return secondErr
	})
	c.Add("first-fail", time.Second, func(context.Context) error {
		calls++
		return firstErr
	})
	err := c.Unwind(context.Background(), logger)
	if calls != 3 {
		t.Fatalf("calls=%d, want 3", calls)
	}
	if !errors.Is(err, firstErr) || !errors.Is(err, secondErr) {
		t.Fatalf("joined error=%v", err)
	}
}

func TestCleanupsTimeoutAndContinue(t *testing.T) {
	start := time.Now()
	c := &Cleanups{}
	c.Add("slow", 20*time.Millisecond, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	var nextRan bool
	c.Add("next", time.Second, func(context.Context) error {
		nextRan = true
		return nil
	})
	err := c.Unwind(context.Background(), nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	if !nextRan {
		t.Fatal("cleanup after timeout was skipped")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout cleanup took too long: %v", time.Since(start))
	}
}

func TestCleanupsClearPreventsExecution(t *testing.T) {
	var ran atomic.Int32
	c := &Cleanups{}
	c.Add("x", time.Second, func(context.Context) error {
		ran.Add(1)
		return nil
	})
	c.Clear()
	if err := c.Unwind(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if ran.Load() != 0 {
		t.Fatal("cleared cleanup ran")
	}
}
