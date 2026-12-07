package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

func TestHealthAndAuth(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	s := New(Deps{Config: cfg})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health status %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized, got %d", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" || !strings.Contains(rec.Body.String(), `"request_id"`) {
		t.Fatalf("missing request id in auth response: headers=%v body=%s", rec.Header(), rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/version", nil)
	req.Header.Set("X-API-Key", "secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("version status %d", rec.Code)
	}
}

func TestCallNodeFiltering(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := telephony.NewManager(context.Background(), logger)
	defer mgr.Close()

	for _, node := range []string{"fs1", "fs2"} {
		e := esl.NewEvent()
		e.Node = node
		e.Set("Event-Name", "CHANNEL_CREATE")
		e.Set("Unique-ID", "leg-"+node)
		e.Set("variable_cc_call_id", "shared")
		mgr.HandleEvent(e)
	}
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr})

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-API-Key", "secret")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := get("/api/v1/calls?node=fs1")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	var calls []telephony.CallInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &calls); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Node != "fs1" {
		t.Fatalf("unexpected fs1 calls: %+v", calls)
	}

	rec = get("/api/v1/calls?node=fs2")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	calls = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &calls); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Node != "fs2" {
		t.Fatalf("unexpected fs2 calls: %+v", calls)
	}

	if rec = get("/api/v1/calls/shared?node=fs1"); rec.Code != http.StatusOK {
		t.Fatalf("detail status %d: %s", rec.Code, rec.Body.String())
	}
	if rec = get("/api/v1/calls/shared"); rec.Code != http.StatusConflict {
		t.Fatalf("ambiguous detail status %d: %s", rec.Code, rec.Body.String())
	}

	rec = get("/api/v1/calls?limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("paginated list status %d: %s", rec.Code, rec.Body.String())
	}
	calls = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &calls); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("paginated calls = %d, want 1", len(calls))
	}
	if rec = get("/api/v1/calls?limit=0"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid pagination status %d", rec.Code)
	}
}

type fakeCallService struct {
	key   telephony.CallKey
	cause string
	err   error
}

func (f *fakeCallService) Hangup(_ context.Context, key telephony.CallKey, cause string) error {
	f.key = key
	f.cause = cause
	return f.err
}

func TestHangupAPI(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := telephony.NewManager(context.Background(), logger)
	defer mgr.Close()

	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", "leg-1")
	e.Set("variable_cc_call_id", "call-hangup")
	mgr.HandleEvent(e)

	svc := &fakeCallService{}
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr, Service: svc})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/calls/call-hangup/hangup?node=fs1&cause=USER_BUSY", nil)
	req.Header.Set("X-API-Key", "secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("hangup status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.key != (telephony.CallKey{Node: "fs1", ID: "call-hangup"}) {
		t.Fatalf("unexpected service key: %+v", svc.key)
	}
	if svc.cause != "USER_BUSY" {
		t.Fatalf("unexpected cause %q", svc.cause)
	}

	svc.err = telephony.ErrCallNotFound
	req = httptest.NewRequest(http.MethodPost, "/api/v1/calls/call-hangup/hangup?node=fs1", nil)
	req.Header.Set("X-API-Key", "secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not found status %d", rec.Code)
	}
}

func TestDebugAndFSXMLAreGated(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	s := New(Deps{Config: cfg})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/esl/api", nil)
	req.Header.Set("X-API-Key", "secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("debug API should be disabled, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/fs/xml", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("fsxml should be disabled, got %d", rec.Code)
	}
}
