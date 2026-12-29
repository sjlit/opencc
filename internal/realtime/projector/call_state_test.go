package projector

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

func TestCallStateProjectorUpsertAndRemove(t *testing.T) {
	sink := &captureStateSink{}
	projector := NewCallStateProjector(sink, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go projector.Run(ctx)
	started := time.Unix(1700000000, 0)
	info := tptypes.CallInfo{
		CallID: "call-1", Node: "fs1", Domain: "example.com", State: "ringing",
		Caller: "1000", Callee: "1001", StartedAt: started,
		Legs: []tptypes.LegInfo{{
			LegID: "leg-1", State: "ringing", DeviceNumber: "2001", UserID: 7, QueueName: "sales",
		}},
	}
	projector.CallUpdated(info)
	batch := waitForBatch(t, sink, time.Second)
	if batch.eventType != schema.TypeCallState || len(batch.changes) != 1 {
		t.Fatalf("unexpected batch: %+v", batch)
	}
	change := batch.changes[0]
	if change.Action != schema.ActionUpsert || change.Key != "fs1:call-1" || change.CallID != "call-1" ||
		len(change.UserIDs) != 1 || change.UserIDs[0] != 7 ||
		len(change.DeviceNumbers) != 1 || change.DeviceNumbers[0] != "2001" ||
		len(change.QueueNames) != 1 || change.QueueNames[0] != "sales" {
		t.Fatalf("unexpected change: %+v", change)
	}
	var decoded tptypes.CallInfo
	if err := json.Unmarshal(change.Item, &decoded); err != nil || decoded.CallID != "call-1" {
		t.Fatalf("item = %s err=%v", change.Item, err)
	}

	projector.CallClosed(info)
	batch = waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 {
		t.Fatalf("unexpected close batch: %+v", batch)
	}
	if got := batch.changes[0]; got.Action != schema.ActionRemove || got.Key != "fs1:call-1" {
		t.Fatalf("unexpected close change: %+v", got)
	}
}
