package app

import (
	"testing"
)

func TestGatewayReloaderCloseStopsEnqueue(t *testing.T) {
	r := NewGatewayReloader(nil, nil)
	r.RequestGateway("default")

	r.mutex.Lock()
	_, pending := r.pending["default"]
	r.mutex.Unlock()
	if !pending {
		t.Fatal("request was not enqueued")
	}

	r.Close()
	r.RequestGateway("closed")
	r.RequestKillGateway("closed", "gw")

	r.mutex.Lock()
	_, pendingClosed := r.pending["closed"]
	r.mutex.Unlock()
	if pendingClosed {
		t.Fatal("request enqueued after Close")
	}
}
