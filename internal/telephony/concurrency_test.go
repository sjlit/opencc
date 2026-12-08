package telephony

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestManagerConcurrentCalls(t *testing.T) {
	const total = 100

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()

	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			callID := fmt.Sprintf("concurrent-call-%d", i)
			legID := fmt.Sprintf("concurrent-leg-%d", i)
			mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", legID, callID, "fs1"))
		}(i)
	}
	wg.Wait()
	waitFor(t, 5*time.Second, func() bool { return mgr.Count() == total })

	for i := 0; i < total; i++ {
		key := CallKey{Node: "fs1", ID: fmt.Sprintf("concurrent-call-%d", i)}
		if _, ok := mgr.Get(key); !ok {
			t.Fatalf("call %s was not created", key.ID)
		}
	}

	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			callID := fmt.Sprintf("concurrent-call-%d", i)
			legID := fmt.Sprintf("concurrent-leg-%d", i)
			mgr.HandleEvent(eventOnNode("CHANNEL_HANGUP_COMPLETE", legID, callID, "fs1"))
			mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", legID, callID, "fs1"))
		}(i)
	}
	wg.Wait()
	waitFor(t, 5*time.Second, func() bool { return mgr.Count() == 0 })

	mgr.mutex.RLock()
	leakedLegs := len(mgr.legToCall)
	mgr.mutex.RUnlock()
	if leakedLegs != 0 {
		t.Fatalf("leg mappings leaked after concurrent close: %d", leakedLegs)
	}
}

func TestManagerDuplicateEventsConcurrently(t *testing.T) {
	const (
		total  = 50
		copies = 5
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()

	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		for copyIndex := 0; copyIndex < copies; copyIndex++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				callID := fmt.Sprintf("duplicate-call-%d", i)
				legID := fmt.Sprintf("duplicate-leg-%d", i)
				mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", legID, callID, "fs1"))
			}(i)
		}
	}
	wg.Wait()
	waitFor(t, 5*time.Second, func() bool { return mgr.Count() == total })

	for i := 0; i < total; i++ {
		for copyIndex := 0; copyIndex < copies; copyIndex++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				callID := fmt.Sprintf("duplicate-call-%d", i)
				legID := fmt.Sprintf("duplicate-leg-%d", i)
				mgr.HandleEvent(eventOnNode("CHANNEL_HANGUP_COMPLETE", legID, callID, "fs1"))
				mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", legID, callID, "fs1"))
			}(i)
		}
	}
	wg.Wait()
	waitFor(t, 5*time.Second, func() bool { return mgr.Count() == 0 })

	mgr.mutex.RLock()
	leakedLegs := len(mgr.legToCall)
	mgr.mutex.RUnlock()
	if leakedLegs != 0 {
		t.Fatalf("leg mappings leaked after duplicate events: %d", leakedLegs)
	}
}

func TestConnectConcurrentSameCall(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "concurrent-connect-call")

	const attempts = 20
	results := make(chan error, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := h.connect.Connect(h.ctx, ConnectRequest{
				CallKey:         CallKey{Node: "fs1", ID: "concurrent-connect-call"},
				SourceLeg:       "leg-a",
				TargetDomain:    "ssa.dialme.cn",
				TargetExtension: "1002",
				Timeout:         5 * time.Second,
			})
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	successes := 0
	busy := 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConnectBusy):
			busy++
		default:
			t.Fatalf("unexpected concurrent connect error: %v", err)
		}
	}
	if successes != 1 || busy != attempts-1 {
		t.Fatalf("successes=%d busy=%d, want 1/%d", successes, busy, attempts-1)
	}
	if pending := h.pendingCount(); pending != 1 {
		t.Fatalf("pending connects = %d, want 1", pending)
	}

	h.connect.CancelCall(CallKey{Node: "fs1", ID: "concurrent-connect-call"})
	waitFor(t, 2*time.Second, func() bool {
		return h.pendingCount() == 0 && !h.calls.IsExtensionBusy("ssa.dialme.cn", "1002")
	})
}
