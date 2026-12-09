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
	lastExtension string
	info          telephony.ExtensionInfo
	result        telephony.ExtensionResult
	err           error
	actions       []string
	transfer      telephony.TransferRequest
}

func (f *fakeExtensionService) Extension(_ context.Context, domain, extension string) (telephony.ExtensionInfo, error) {
	f.lastExtension = extension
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

func (f *fakeExtensionService) Agents(context.Context, string) ([]telephony.AgentInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	return []telephony.AgentInfo{{
		Extension: "1001",
		Domain:    "example.com",
		State:     telephony.AgentAvailable,
	}}, nil
}

func (f *fakeExtensionService) AgentLogin(_ context.Context, _ string, extension string) (telephony.AgentInfo, error) {
	f.lastExtension = extension
	if f.err != nil {
		return telephony.AgentInfo{}, f.err
	}
	f.actions = append(f.actions, "login")
	return telephony.AgentInfo{Extension: "1001", Domain: "example.com", State: telephony.AgentAvailable}, nil
}

func (f *fakeExtensionService) AgentLogout(context.Context, string, string) (telephony.AgentInfo, error) {
	if f.err != nil {
		return telephony.AgentInfo{}, f.err
	}
	f.actions = append(f.actions, "logout")
	return telephony.AgentInfo{Extension: "1001", Domain: "example.com", State: telephony.AgentLoggedOut}, nil
}

func (f *fakeExtensionService) AgentPause(_ context.Context, _, _, reason string) (telephony.AgentInfo, error) {
	if f.err != nil {
		return telephony.AgentInfo{}, f.err
	}
	f.actions = append(f.actions, "pause:"+reason)
	return telephony.AgentInfo{Extension: "1001", Domain: "example.com", State: telephony.AgentPaused, PauseReason: reason}, nil
}

func (f *fakeExtensionService) AgentResume(context.Context, string, string) (telephony.AgentInfo, error) {
	if f.err != nil {
		return telephony.AgentInfo{}, f.err
	}
	f.actions = append(f.actions, "resume")
	return telephony.AgentInfo{Extension: "1001", Domain: "example.com", State: telephony.AgentAvailable}, nil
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
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Extensions: svc})
}

func TestOwnExtensionRoutesUseTokenExtension(t *testing.T) {
	svc := &fakeExtensionService{}
	s := newExtensionTestServer(svc)

	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/extension", nil), testDomain, "agent", "2002")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"extension":"2002"`) {
		t.Fatalf("own extension status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.lastExtension != "2002" {
		t.Fatalf("extension = %q", svc.lastExtension)
	}

	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodPost, "/api/v1/agent/login", nil), testDomain, "agent", "2002")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("own agent login status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.lastExtension != "2002" {
		t.Fatalf("agent login extension = %q", svc.lastExtension)
	}

	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/extension", nil), testDomain, "admin", "")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "USER_EXTENSION_REQUIRED") {
		t.Fatalf("missing extension status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestExtensionTransferRejectsCrossDomain(t *testing.T) {
	svc := &fakeExtensionService{}
	s := newExtensionTestServer(svc)

	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodPost, "/api/v1/extension/transfer",
		strings.NewReader(`{"target":"2000","target_domain":"other.example.com"}`)), testDomain, "agent", "2002")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-domain transfer status=%d body=%s", rec.Code, rec.Body.String())
	}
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

	req := httptest.NewRequest(http.MethodGet, "/api/v1/extensions/1001", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get extension status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"call_id":"call-1"`) {
		t.Fatalf("unexpected body %s", rec.Body.String())
	}

	for _, action := range []string{"answer", "hangup", "hold", "unhold", "mute", "unmute"} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/extensions/1001/"+action, nil)
		req = authorizeTestRequest(req, testDomain)
		rec = httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d: %s", action, rec.Code, rec.Body.String())
		}
	}
	if len(svc.actions) != 6 {
		t.Fatalf("actions = %v", svc.actions)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/extensions/1001/transfer", strings.NewReader(`{"target":"2000","context":"default","mode":"dialplan"}`))
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("transfer status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.transfer.Target != "2000" || svc.transfer.Context != "default" || svc.transfer.Mode != "dialplan" {
		t.Fatalf("unexpected transfer %+v", svc.transfer)
	}
}

func TestAgentAPI(t *testing.T) {
	svc := &fakeExtensionService{}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"extension":"1001"`) {
		t.Fatalf("agents status %d: %s", rec.Code, rec.Body.String())
	}

	cases := []struct {
		path   string
		status string
		action string
	}{
		{"/agent/login", "agent_logged_in", "login"},
		{"/agent/pause?reason=break", "agent_paused", "pause:break"},
		{"/agent/resume", "agent_resumed", "resume"},
		{"/agent/logout", "agent_logged_out", "logout"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/extensions/1001"+tc.path, nil)
		req = authorizeTestRequest(req, testDomain)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d: %s", tc.path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"status":"`+tc.status+`"`) {
			t.Fatalf("%s unexpected body %s", tc.path, rec.Body.String())
		}
	}
	if len(svc.actions) != len(cases) {
		t.Fatalf("actions = %v", svc.actions)
	}
	for i, tc := range cases {
		if svc.actions[i] != tc.action {
			t.Fatalf("actions = %v, want %s", svc.actions, tc.action)
		}
	}

	svc.err = telephony.ErrAgentBusy
	req = httptest.NewRequest(http.MethodPost, "/api/v1/extensions/1001/agent/logout", nil)
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "AGENT_BUSY") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExtensionAPIErrors(t *testing.T) {
	svc := &fakeExtensionService{err: telephony.ErrNoActiveCall}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/extensions/1001/hangup", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "EXTENSION_IDLE") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	svc.err = telephony.ErrExtensionBusy
	req = httptest.NewRequest(http.MethodPost, "/api/v1/extensions/1001/answer", nil)
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "EXTENSION_BUSY") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExtensionAPIWithoutControl(t *testing.T) {
	s := newExtensionTestServer(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/extensions/1001", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}
