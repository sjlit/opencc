package push

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

func FuzzAppendJSONString(f *testing.F) {
	for _, seed := range []string{"plain", "quote\"slash\\", "line\nbreak", "中文", "\xff\xfe"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		encoded := appendJSONString(nil, value)
		var got string
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatalf("invalid encoded JSON %q: %v", encoded, err)
		}
		wantBytes, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var want string
		if err := json.Unmarshal(wantBytes, &want); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("decoded %q, want %q", got, want)
		}
	})
}

func FuzzAppendDeltaFrame(f *testing.F) {
	f.Add("sub-1", "remove-a", `{"call_id":"call-1"}`)
	f.Add("sub-\"2\"", "remove-\n", `{"call_id":"call-2","state":"ringing"}`)
	f.Fuzz(func(t *testing.T, id, removeKey, rawUpsert string) {
		if !json.Valid([]byte(rawUpsert)) {
			return
		}
		frame := deltaFrame{
			Op:       opDelta,
			ID:       id,
			Type:     schema.TypeCallState,
			Time:     time.Unix(1700000000, 123456789).UTC(),
			Revision: 7,
			Data: schema.Delta{
				Upsert: []json.RawMessage{json.RawMessage(rawUpsert)},
				Remove: []string{removeKey},
			},
		}
		wantBytes := appendDeltaFrame(nil, frame)
		standardBytes, err := marshalFrame(frame)
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if err := json.Unmarshal(standardBytes, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(wantBytes, &got); err != nil {
			t.Fatalf("custom frame is invalid JSON: %v\n%s", err, wantBytes)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("frame mismatch\nwant: %s\n got: %s", standardBytes, wantBytes)
		}
	})
}
