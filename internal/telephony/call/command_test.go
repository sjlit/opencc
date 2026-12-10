package call

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testCall(t *testing.T) *Call {
	t.Helper()
	return newCall(context.Background(), CallKey{Node: "fs1", ID: "command-test"},
		"example.com", time.Now(), testLogger(), nil, nil, time.Second, 0)
}

func TestCallCommandUsesLatestSnapshot(t *testing.T) {
	call := testCall(t)
	var got CallInfo
	if err := call.Command(context.Background(), func(_ context.Context, info CallInfo) error {
		got = info
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got.CallID != "command-test" || got.State != StateInitiated.String() {
		t.Fatalf("snapshot = %+v", got)
	}
}

func TestCallCommandRejectsEndedCall(t *testing.T) {
	call := testCall(t)
	call.close()

	called := false
	err := call.Command(context.Background(), func(context.Context, CallInfo) error {
		called = true
		return nil
	})
	if err != ErrCallNotFound {
		t.Fatalf("error = %v, want ErrCallNotFound", err)
	}
	if called {
		t.Fatal("callback must not run for an ended call")
	}
}

func TestCallCommandSerializes(t *testing.T) {
	call := testCall(t)
	var active atomic.Int32
	var maxActive atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := call.Command(context.Background(), func(context.Context, CallInfo) error {
				current := active.Add(1)
				defer active.Add(-1)
				for {
					previous := maxActive.Load()
					if current <= previous || maxActive.CompareAndSwap(previous, current) {
						break
					}
				}
				time.Sleep(5 * time.Millisecond)
				return nil
			}); err != nil {
				t.Errorf("command: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := maxActive.Load(); got > 1 {
		t.Fatalf("commands overlapped: max active = %d", got)
	}
}

func TestCallCommandUnlocksAfterPanic(t *testing.T) {
	call := testCall(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_ = call.Command(context.Background(), func(context.Context, CallInfo) error {
			panic("boom")
		})
	}()

	called := false
	if err := call.Command(context.Background(), func(context.Context, CallInfo) error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("command after panic: %v", err)
	}
	if !called {
		t.Fatal("command lock was not released after panic")
	}
}
