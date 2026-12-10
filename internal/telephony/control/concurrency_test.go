package control

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestConnectConcurrentSameCall(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "concurrent-connect-call")

	const attempts = 20
	results := make(chan error, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Go(func() {
			_, err := h.connect.Connect(h.ctx, ConnectRequest{
				CallKey:            CallKey{Node: "fs1", ID: "concurrent-connect-call"},
				SourceLegID:        "leg-a",
				TargetDomain:       "ssa.dialme.cn",
				TargetDeviceNumber: "1002",
				Timeout:            5 * time.Second,
			})
			results <- err
		})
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
		return h.pendingCount() == 0 && !h.calls.IsDeviceBusy("ssa.dialme.cn", "1002")
	})
}
