package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestMaintenanceLeaseHoldsAcrossConnections(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	name := fmt.Sprintf("lease-test-%d", time.Now().UnixNano())

	ranOuter := 0
	ranInner := 0
	err := st.WithMaintenanceLease(ctx, name, func() error {
		ranOuter++
		if err := st.WithMaintenanceLease(ctx, name, func() error {
			ranInner++
			return nil
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("outer lease: %v", err)
	}
	if ranOuter != 1 || ranInner != 0 {
		t.Fatalf("outer=%d inner=%d, want 1/0", ranOuter, ranInner)
	}

	ranAfter := 0
	if err := st.WithMaintenanceLease(ctx, name, func() error {
		ranAfter++
		return nil
	}); err != nil {
		t.Fatalf("lease after release: %v", err)
	}
	if ranAfter != 1 {
		t.Fatalf("lease was not released, ranAfter=%d", ranAfter)
	}
}

func TestMaintenanceLeaseReleasesOnError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	name := fmt.Sprintf("lease-error-test-%d", time.Now().UnixNano())
	wantErr := errors.New("work failed")
	if err := st.WithMaintenanceLease(ctx, name, func() error {
		return wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("err=%v, want %v", err, wantErr)
	}
	ran := false
	if err := st.WithMaintenanceLease(ctx, name, func() error {
		ran = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("lease remained held after callback error")
	}
}
