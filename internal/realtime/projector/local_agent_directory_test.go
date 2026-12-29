package projector

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
)

func TestLocalAgentDirectoryProjectorOnlyPublishesLocalViews(t *testing.T) {
	views := &fakeViews{}
	views.set("example.com", tpregistry.AgentView{
		UserID: 7, Domain: "example.com", ACDState: tpregistry.AcdStateAvailable,
		CurrentDeviceNumber: "1001", Registered: true, StateSince: time.Now().UTC(),
	})
	sink := &captureStateSink{}
	projector := NewLocalAgentDirectoryProjector(LocalAgentDirectoryOptions{
		Domains: []string{"example.com"},
		Views:   views,
		Sink:    sink,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projector.Init(ctx)
	init := sink.take()
	if len(init) != 1 || len(init[0].changes) != 1 {
		t.Fatalf("init batches: %+v", init)
	}
	var item schema.AgentState
	if err := json.Unmarshal(init[0].changes[0].Item, &item); err != nil {
		t.Fatal(err)
	}
	if item.UserID != 7 || item.ACDState != string(tpregistry.AcdStateAvailable) || item.Username != "" {
		t.Fatalf("unexpected local agent item: %+v", item)
	}

	go projector.Run(ctx)
	views.set("example.com")
	projector.NotifyRuntimeChanged()
	batch := waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Action != schema.ActionRemove || batch.changes[0].Key != "7" {
		t.Fatalf("remove batch = %+v", batch)
	}
}
