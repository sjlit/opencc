package push

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/metrics"
)

func TestAppendDeltaFrameMatchesStandardJSON(t *testing.T) {
	location := time.FixedZone("UTC+8", 8*60*60)
	frame := deltaFrame{
		Op:       opDelta,
		ID:       "sub-\"1\"\n\u2028-\xff",
		Type:     schema.TypeCallState,
		Time:     time.Date(2026, 12, 28, 10, 11, 12, 123456789, location),
		Revision: 42,
		Data: schema.Delta{
			Upsert: []json.RawMessage{
				json.RawMessage(`{"call_id":"call-1","state":"ringing"}`),
				json.RawMessage(`{"call_id":"call-2","state":"answered"}`),
			},
			Remove: []string{`fs1/call-"3"`, "fs1/\nline", "队列/中文"},
		},
	}
	wantBytes, err := marshalFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes := appendDeltaFrame(nil, frame)
	var want, got any
	if err := json.Unmarshal(wantBytes, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(gotBytes, &got); err != nil {
		t.Fatalf("custom frame is invalid JSON: %v\n%s", err, gotBytes)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("frame mismatch\nwant: %s\n got: %s", wantBytes, gotBytes)
	}
}

func TestAppendDeltaFrameEmptyData(t *testing.T) {
	frame := deltaFrame{
		Op:   opDelta,
		ID:   "sub-1",
		Type: schema.TypeCallState,
		Time: time.Unix(0, 0).UTC(),
	}
	gotBytes := appendDeltaFrame(nil, frame)
	var got map[string]any
	if err := json.Unmarshal(gotBytes, &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := got["revision"]; ok {
		t.Fatalf("zero revision should be omitted: %s", gotBytes)
	}
	data, ok := got["data"].(map[string]any)
	if !ok || len(data) != 0 {
		t.Fatalf("empty delta data = %#v", got["data"])
	}
}

func TestApplyStateDropsInvalidJSONAndRecordsMetric(t *testing.T) {
	hub := NewHub(HubOptions{})
	counter := metrics.Counter("push_invalid_state_total", nil)
	before := counter.Load()
	hub.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "bad", Item: json.RawMessage(`{"broken"`)},
		{Action: schema.ActionUpsert, Key: "empty"},
	})
	if got := counter.Load() - before; got != 2 {
		t.Fatalf("invalid state counter delta = %d, want 2", got)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.states) != 0 {
		t.Fatalf("invalid changes created state collections: %+v", hub.states)
	}
}
