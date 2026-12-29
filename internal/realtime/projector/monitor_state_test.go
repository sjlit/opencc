package projector

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
	tpmonitor "github.com/sjlit/opencc/internal/telephony/monitor"
)

type fakeMonitorSource struct {
	mu       sync.Mutex
	sessions []tpmonitor.MonitorState
}

func (f *fakeMonitorSource) List(_ context.Context, _ string, _ bool) []tpmonitor.MonitorState {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]tpmonitor.MonitorState, len(f.sessions))
	copy(out, f.sessions)
	return out
}

func (f *fakeMonitorSource) set(sessions ...tpmonitor.MonitorState) {
	f.mu.Lock()
	f.sessions = sessions
	f.mu.Unlock()
}

func TestMonitorStateProjectorPublishesChanges(t *testing.T) {
	src := &fakeMonitorSource{}
	src.set(tpmonitor.MonitorState{
		ID: "mon-1", Domain: "example.com", Node: "fs1", TargetCallID: "call-1",
		SupervisorDeviceNumber: "1001", TargetDeviceNumber: "2001", Mode: "listen", State: "active",
		RequestedAt: time.Unix(1700000000, 0),
	})
	sink := &captureStateSink{}
	projector := NewMonitorStateProjector(MonitorStateProjectorOptions{
		Domains: []string{"example.com"}, Source: src, Sink: sink,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projector.Init(ctx)
	init := sink.take()
	if len(init) != 1 || len(init[0].changes) != 1 {
		t.Fatalf("init batches: %+v", init)
	}
	change := init[0].changes[0]
	if change.Action != schema.ActionUpsert || change.Key != "mon-1" || change.CallID != "call-1" || len(change.DeviceNumbers) != 2 {
		t.Fatalf("unexpected init change: %+v", change)
	}
	var state tpmonitor.MonitorState
	if err := json.Unmarshal(change.Item, &state); err != nil || state.Mode != tpmonitor.MonitorListen {
		t.Fatalf("item = %s err=%v", change.Item, err)
	}

	go projector.Run(ctx)
	src.set(tpmonitor.MonitorState{
		ID: "mon-1", Domain: "example.com", Node: "fs1", TargetCallID: "call-1",
		SupervisorDeviceNumber: "1001", TargetDeviceNumber: "2001", Mode: "barge", State: "active",
		RequestedAt: time.Unix(1700000000, 0),
	})
	projector.NotifyStateChanged("example.com")
	batch := waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Key != "mon-1" || batch.changes[0].Action != schema.ActionUpsert {
		t.Fatalf("unexpected update batch: %+v", batch)
	}

	src.set()
	projector.NotifyStateChanged("example.com")
	batch = waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Action != schema.ActionRemove || batch.changes[0].Key != "mon-1" {
		t.Fatalf("unexpected remove batch: %+v", batch)
	}
}
