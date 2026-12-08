package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/telephony"
)

type fakeExtensionService struct {
	info     telephony.ExtensionInfo
	result   telephony.ExtensionResult
	err      error
	actions  []string
	transfer telephony.TransferRequest
}

func (f *fakeExtensionService) Extension(_ context.Context, domain, extension string) (telephony.ExtensionInfo, error) {
	if f.err != nil {
		return telephony.ExtensionInfo{}, f.err
	}
	info := f.info
	if info.Extension == "" {
		info.Extension = extension
	}
	if info.Domain == "" {
		info.Domain = domain
	}
	return info, nil
}

func (f *fakeExtensionService) action(name string) (telephony.ExtensionResult, error) {
	f.actions = append(f.actions, name)
	if f.err != nil {
		return telephony.ExtensionResult{}, f.err
	}
	result := f.result
	if result.Extension == "" {
		result.Extension = "1001"
	}
	if result.Domain == "" {
		result.Domain = "example.com"
	}
	return result, nil
}

func (f *fakeExtensionService) AnswerExtension(context.Context, string, string) (telephony.ExtensionResult, error) {
	return f.action("answer")
}

func (f *fakeExtensionService) HangupExtension(context.Context, string, string, string) (telephony.ExtensionResult, error) {
	return f.action("hangup")
}

func (f *fakeExtensionService) TransferExtension(_ context.Context, _ string, _ string, req telephony.TransferRequest) (telephony.ExtensionResult, error) {
	f.transfer = req
	return f.action("transfer")
}

func (f *fakeExtensionService) HoldExtension(context.Context, string, string) (telephony.ExtensionResult, error) {
	return f.action("hold")
}

func (f *fakeExtensionService) UnholdExtension(context.Context, string, string) (telephony.ExtensionResult, error) {
	return f.action("unhold")
}

func (f *fakeExtensionService) MuteExtension(context.Context, string, string) (telephony.ExtensionResult, error) {
	return f.action("mute")
}

func (f *fakeExtensionService) UnmuteExtension(context.Context, string, string) (telephony.ExtensionResult, error) {
	return f.action("unmute")
}

func newExtensionTestServer(svc telephony.ExtensionService) *Server {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Extensions: svc})
}

func TestExtensionAPI(t *testing.T) {
	svc := &fakeExtensionService{
		info: telephony.ExtensionInfo{
			Extension: "1001",
			Domain:    "example.com",
			State:     "talking",
			Call:      &telephony.ExtensionCall{CallID: "call-1", Node: "fs1", LegID: "leg-a"},
		},
		result: telephony.ExtensionResult{Extension: "1001", CallID: "call-1", Node: "fs1"},
	}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/domains/example.com/extensions/1001", nil)
	req.Header.Set("X-API-Key", "secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get extension status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"call_id":"call-1"`) {
		t.Fatalf("unexpected body %s", rec.Body.String())
	}

	for _, action := range []string{"answer", "hangup", "hold", "unhold", "mute", "unmute"} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/domains/example.com/extensions/1001/"+action, nil)
		req.Header.Set("X-API-Key", "secret")
		rec = httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d: %s", action, rec.Code, rec.Body.String())
		}
	}
	if len(svc.actions) != 6 {
		t.Fatalf("actions = %v", svc.actions)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/domains/example.com/extensions/1001/transfer", strings.NewReader(`{"target":"2000","context":"default","mode":"dialplan"}`))
	req.Header.Set("X-API-Key", "secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("transfer status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.transfer.Target != "2000" || svc.transfer.Context != "default" || svc.transfer.Mode != "dialplan" {
		t.Fatalf("unexpected transfer %+v", svc.transfer)
	}
}

func TestExtensionAPIErrors(t *testing.T) {
	svc := &fakeExtensionService{err: telephony.ErrNoActiveCall}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/domains/example.com/extensions/1001/hangup", nil)
	req.Header.Set("X-API-Key", "secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "EXTENSION_IDLE") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	svc.err = telephony.ErrExtensionBusy
	req = httptest.NewRequest(http.MethodPost, "/api/v1/domains/example.com/extensions/1001/answer", nil)
	req.Header.Set("X-API-Key", "secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "EXTENSION_BUSY") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExtensionAPIWithoutControl(t *testing.T) {
	s := newExtensionTestServer(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/domains/example.com/extensions/1001", nil)
	req.Header.Set("X-API-Key", "secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}
