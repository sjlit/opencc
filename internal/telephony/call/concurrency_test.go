package call

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestManagerConcurrentCalls(t *testing.T) {
	const total = 100

	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()

	var wg sync.WaitGroup
	for i := range total {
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

	for i := range total {
		key := CallKey{Node: "fs1", ID: fmt.Sprintf("concurrent-call-%d", i)}
		if _, ok := mgr.Get(key); !ok {
			t.Fatalf("call %s was not created", key.ID)
		}
	}

	for i := range total {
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

	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()

	var wg sync.WaitGroup
	for i := range total {
		for range copies {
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

	for i := range total {
		for range copies {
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
