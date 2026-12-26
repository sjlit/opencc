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
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

type fakeDeviceService struct {
	lastDeviceNumber string
	lastUserID       uint64
	info             telephony.DeviceInfo
	result           telephony.DeviceResult
	err              error
	actions          []string
	transfer         telephony.TransferRequest
	dtmf             telephony.DTMFRequest
}

func (f *fakeDeviceService) Device(_ context.Context, domain, number string) (telephony.DeviceInfo, error) {
	f.lastDeviceNumber = number
	if f.err != nil {
		return telephony.DeviceInfo{}, f.err
	}
	info := f.info
	if info.Number == "" {
		info.Number = number
	}
	if info.Domain == "" {
		info.Domain = domain
	}
	return info, nil
}

func (f *fakeDeviceService) action(name string) (telephony.DeviceResult, error) {
	f.actions = append(f.actions, name)
	if f.err != nil {
		return telephony.DeviceResult{}, f.err
	}
	result := f.result
	if result.DeviceNumber == "" {
		result.DeviceNumber = "1001"
	}
	if result.Domain == "" {
		result.Domain = "example.com"
	}
	return result, nil
}

func (f *fakeDeviceService) Agents(context.Context, string) ([]telephony.AgentView, error) {
	if f.err != nil {
		return nil, f.err
	}
	return []telephony.AgentView{{
		UserID:              1,
		Domain:              "example.com",
		ACDState:            telephony.AcdWrapUp,
		CurrentDeviceNumber: "1001",
		WrapUpCallID:        "call-wrap-1",
		WrapUpQueueName:     "support",
		LastCallID:          "call-last-1",
		LastCallNode:        "fs1",
		LastQueueName:       "support",
	}}, nil
}

func (f *fakeDeviceService) AgentLogin(_ context.Context, _ string, userID uint64, deviceNumber string) (telephony.AgentView, error) {
	f.lastUserID = userID
	f.lastDeviceNumber = deviceNumber
	if f.err != nil {
		return telephony.AgentView{}, f.err
	}
	f.actions = append(f.actions, "login")
	return telephony.AgentView{UserID: userID, Domain: "example.com", ACDState: telephony.AcdAvailable, CurrentDeviceNumber: deviceNumber}, nil
}

func (f *fakeDeviceService) AgentLogout(context.Context, string, uint64) (telephony.AgentView, error) {
	if f.err != nil {
		return telephony.AgentView{}, f.err
	}
	f.actions = append(f.actions, "logout")
	return telephony.AgentView{UserID: 1, Domain: "example.com", ACDState: telephony.AcdLoggedOut}, nil
}

func (f *fakeDeviceService) AgentPause(_ context.Context, _ string, _ uint64, reason string) (telephony.AgentView, error) {
	if f.err != nil {
		return telephony.AgentView{}, f.err
	}
	f.actions = append(f.actions, "pause:"+reason)
	return telephony.AgentView{UserID: 1, Domain: "example.com", ACDState: telephony.AcdPaused, PauseReason: reason}, nil
}

func (f *fakeDeviceService) AgentResume(context.Context, string, uint64) (telephony.AgentView, error) {
	if f.err != nil {
		return telephony.AgentView{}, f.err
	}
	f.actions = append(f.actions, "resume")
	return telephony.AgentView{UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable}, nil
}

func (f *fakeDeviceService) AgentFinishWrapUp(context.Context, string, uint64) (telephony.AgentView, error) {
	if f.err != nil {
		return telephony.AgentView{}, f.err
	}
	f.actions = append(f.actions, "finish_wrap_up")
	return telephony.AgentView{UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable}, nil
}

func (f *fakeDeviceService) AnswerDevice(context.Context, string, string) (telephony.DeviceResult, error) {
	return f.action("answer")
}

func (f *fakeDeviceService) HangupDevice(context.Context, string, string, string) (telephony.DeviceResult, error) {
	return f.action("hangup")
}

func (f *fakeDeviceService) HangupDeviceLeg(context.Context, string, string, string) (telephony.DeviceResult, error) {
	return f.action("hangup_leg")
}

func (f *fakeDeviceService) SendDTMFDevice(_ context.Context, _ string, number string, req telephony.DTMFRequest) (telephony.DeviceResult, error) {
	f.lastDeviceNumber = number
	f.dtmf = req
	return f.action("dtmf")
}

func (f *fakeDeviceService) StartConsult(_ context.Context, domain, number string, req telephony.ConsultRequest) (telephony.ConsultView, error) {
	return telephony.ConsultView{Domain: domain, DeviceNumber: number, TargetDeviceNumber: req.Target, State: telephony.ConsultRinging}, nil
}

func (f *fakeDeviceService) CompleteConsult(_ context.Context, domain, number string) (telephony.ConsultView, error) {
	return telephony.ConsultView{Domain: domain, DeviceNumber: number, State: telephony.ConsultCompleting}, nil
}

func (f *fakeDeviceService) CancelConsult(_ context.Context, domain, number string) (telephony.ConsultView, error) {
	return telephony.ConsultView{Domain: domain, DeviceNumber: number, State: telephony.ConsultCanceling}, nil
}

func (f *fakeDeviceService) GetConsult(_ context.Context, _ string, _ string) (*telephony.ConsultView, error) {
	return nil, nil
}

func (f *fakeDeviceService) ReleaseDevice(_ context.Context, _ string, number string) (telephony.DeviceResult, error) {
	return telephony.DeviceResult{DeviceNumber: number}, nil
}

func (f *fakeDeviceService) TransferDevice(_ context.Context, _ string, _ string, req telephony.TransferRequest) (telephony.DeviceResult, error) {
	f.transfer = req
	return f.action("transfer")
}

func (f *fakeDeviceService) HoldDevice(context.Context, string, string) (telephony.DeviceResult, error) {
	return f.action("hold")
}

func (f *fakeDeviceService) UnholdDevice(context.Context, string, string) (telephony.DeviceResult, error) {
	return f.action("unhold")
}

func (f *fakeDeviceService) MuteDevice(context.Context, string, string) (telephony.DeviceResult, error) {
	return f.action("mute")
}

func (f *fakeDeviceService) UnmuteDevice(context.Context, string, string) (telephony.DeviceResult, error) {
	return f.action("unmute")
}

func newExtensionTestServer(svc telephony.DeviceService) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, DeviceControl: svc})
}

func TestDTMFEndpoints(t *testing.T) {
	svc := &fakeDeviceService{}
	s := newExtensionTestServer(svc)
	post := func(path, body, role, extension string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = authorizeTestRequestWith(req, testDomain, role, extension)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	// The workspace route needs no permission code and acts on the token's device.
	rec := post("/api/v1/me/device/dtmf", `{"digits":"123#","duration_ms":300,"target":"peer"}`, "agent", "2002")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"dtmf_sent"`) {
		t.Fatalf("own dtmf status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.dtmf.Digits != "123#" || svc.dtmf.DurationMS != 300 || svc.dtmf.Target != "peer" || svc.lastDeviceNumber != "2002" {
		t.Fatalf("own dtmf request = %+v on device %q", svc.dtmf, svc.lastDeviceNumber)
	}

	// The supervisor routes are bound to monitor.call.dtmf.
	if rec = post("/api/v1/devices/1001/dtmf", `{"digits":"1"}`, "supervisor", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("dtmf without permission status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec = post("/api/v1/devices/1001/dtmf", `{"digits":"1"}`, "admin", ""); rec.Code != http.StatusOK {
		t.Fatalf("device dtmf status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec = post("/api/v1/devices/1001/dtmf", `{"digits":"1"`, "admin", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed dtmf body status=%d body=%s", rec.Code, rec.Body.String())
	}

	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := telephony.NewManager(context.Background(), logger)
	defer mgr.Close()
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", "leg-1")
	e.Set("variable_cc_call_id", "call-dtmf")
	e.Set("variable_cc_domain", testDomain)
	mgr.HandleEvent(e)
	calls := &fakeCallService{}
	s = New(Deps{Config: cfg, Logger: logger, Calls: mgr, Service: calls})
	if rec = post("/api/v1/calls/call-dtmf/legs/leg-1/dtmf", `{"digits":"5","target":"self"}`, "admin", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"leg_id":"leg-1"`) {
		t.Fatalf("leg dtmf status=%d body=%s", rec.Code, rec.Body.String())
	}
	if calls.dtmfReq.Digits != "5" || calls.dtmfReq.Target != "self" || calls.key.ID != "call-dtmf" {
		t.Fatalf("leg dtmf request = %+v for call %+v", calls.dtmfReq, calls.key)
	}
}

func TestOwnExtensionRoutesUseTokenExtension(t *testing.T) {
	svc := &fakeDeviceService{}
	s := newExtensionTestServer(svc)

	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/me/device", nil), testDomain, "agent", "2002")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"number":"2002"`) {
		t.Fatalf("own extension status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.lastDeviceNumber != "2002" {
		t.Fatalf("extension = %q", svc.lastDeviceNumber)
	}

	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodPost, "/api/v1/me/agent/login", nil), testDomain, "agent", "2002")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("own agent login status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.lastDeviceNumber != "2002" {
		t.Fatalf("agent login extension = %q", svc.lastDeviceNumber)
	}

	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/me/device", nil), testDomain, "admin", "")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "DEVICE_REQUIRED") {
		t.Fatalf("missing extension status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestExtensionTransferRejectsCrossDomain(t *testing.T) {
	svc := &fakeDeviceService{}
	s := newExtensionTestServer(svc)

	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodPost, "/api/v1/me/device/transfer",
		strings.NewReader(`{"target":"2000","target_domain":"other.example.com"}`)), testDomain, "agent", "2002")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-domain transfer status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestExtensionAPI(t *testing.T) {
	svc := &fakeDeviceService{
		info: telephony.DeviceInfo{
			Number: "1001",
			Domain: "example.com",
			State:  "talking",
			Call:   &telephony.DeviceCall{CallID: "call-1", Node: "fs1", LegID: "leg-a"},
		},
		result: telephony.DeviceResult{DeviceNumber: "1001", CallID: "call-1", Node: "fs1"},
	}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/1001", nil)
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
		req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/1001/"+action, nil)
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

	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/1001/transfer", strings.NewReader(`{"target":"2000","context":"default","transfer_mode":"dialplan"}`))
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("transfer status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.transfer.Target != "2000" || svc.transfer.Context != "default" || svc.transfer.TransferMode != "dialplan" {
		t.Fatalf("unexpected transfer %+v", svc.transfer)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/1001/transfer",
		strings.NewReader(`{"target":"2000","transfer_mode":"device","source_leg_id":"leg-1"}`))
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("device transfer with source_leg_id status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAgentAPI(t *testing.T) {
	svc := &fakeDeviceService{}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents", nil)
	req = authorizeTestRequestWith(req, testDomain, "supervisor", "")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"user_id":1`) {
		t.Fatalf("agents status %d: %s", rec.Code, body)
	}
	for _, field := range []string{
		`"wrap_up_call_id":"call-wrap-1"`,
		`"wrap_up_queue_name":"support"`,
		`"last_call_id":"call-last-1"`,
		`"last_call_node":"fs1"`,
		`"last_queue_name":"support"`,
	} {
		if !strings.Contains(body, field) {
			t.Fatalf("agents response missing %s: %s", field, body)
		}
	}

	cases := []struct {
		path   string
		status string
		action string
	}{
		{"/me/agent/login", "agent_logged_in", "login"},
		{"/me/agent/pause?reason=break", "agent_paused", "pause:break"},
		{"/me/agent/resume", "agent_resumed", "resume"},
		{"/me/agent/logout", "agent_logged_out", "logout"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/v1"+tc.path, nil)
		req = authorizeTestRequest(req, testDomain)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d: %s", tc.path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"result":"`+tc.status+`"`) {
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
	req = httptest.NewRequest(http.MethodPost, "/api/v1/me/agent/logout", nil)
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "AGENT_BUSY") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExtensionAPIErrors(t *testing.T) {
	svc := &fakeDeviceService{err: telephony.ErrNoActiveCall}
	s := newExtensionTestServer(svc)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/1001/hangup", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "DEVICE_IDLE") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	svc.err = telephony.ErrDeviceBusy
	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/1001/answer", nil)
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "DEVICE_BUSY") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	svc.err = telephony.ErrCallNotBridged
	req = httptest.NewRequest(http.MethodPost, "/api/v1/devices/1001/hold", nil)
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CALL_NOT_BRIDGED") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExtensionAPIWithoutControl(t *testing.T) {
	s := newExtensionTestServer(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/1001", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}
