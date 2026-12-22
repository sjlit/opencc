package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

type testAPIEnvelope struct {
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
	RequestID string          `json:"request_id"`
}

// decodeAPIData unmarshals the data field of the uniform API envelope.
func decodeAPIData(t *testing.T, rec *httptest.ResponseRecorder, dst any) error {
	t.Helper()
	var env testAPIEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		return err
	}
	if env.Code != "OK" {
		t.Fatalf("unexpected API code %q: %s", env.Code, rec.Body.String())
	}
	if env.RequestID == "" {
		t.Fatalf("missing request_id in envelope: %s", rec.Body.String())
	}
	return json.Unmarshal(env.Data, dst)
}

func fakePage[T any](items []T, limit, offset int) ([]T, int64) {
	total := int64(len(items))
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []T{}, total
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end], total
}
