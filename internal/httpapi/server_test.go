package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

func TestHealthAndAuth(t *testing.T) {
	cfg := config.Default()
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
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("version status %d", rec.Code)
	}
}

func TestCallNodeFiltering(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	for _, node := range []string{"fs1", "fs2"} {
		e := esl.NewEvent()
		e.Node = node
		e.Set("Event-Name", "CHANNEL_CREATE")
		e.Set("Unique-ID", "leg-"+node)
		e.Set("variable_cc_call_id", "shared")
		e.Set("variable_cc_domain", "example.com")
		mgr.HandleEvent(e)
	}
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr})

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = authorizeTestRequest(req, testDomain)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := get("/api/v1/calls?node=fs1")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items []tptypes.CallInfo `json:"items"`
	}
	if err := decodeAPIData(t, rec, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Node != "fs1" {
		t.Fatalf("unexpected fs1 calls: %+v", page.Items)
	}

	rec = get("/api/v1/calls?node=fs2")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	page.Items = nil
	if err := decodeAPIData(t, rec, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Node != "fs2" {
		t.Fatalf("unexpected fs2 calls: %+v", page.Items)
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
	page.Items = nil
	if err := decodeAPIData(t, rec, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("paginated calls = %d, want 1", len(page.Items))
	}
	if rec = get("/api/v1/calls?limit=0"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid pagination status %d", rec.Code)
	}
}

type fakeCallService struct {
	key          tptypes.CallKey
	cause        string
	err          error
	originateReq tpcontrol.OriginateRequest
	transferReq  tpcontrol.TransferRequest
	dtmfReq      tpcontrol.DTMFRequest
	actions      []string
}

func (f *fakeCallService) Originate(_ context.Context, req tpcontrol.OriginateRequest) (tpcontrol.OriginateResult, error) {
	f.originateReq = req
	if f.err != nil {
		return tpcontrol.OriginateResult{}, f.err
	}
	return tpcontrol.OriginateResult{Node: req.Node, CallID: "generated-call-id", JobID: "job-1"}, nil
}

func (f *fakeCallService) Hangup(_ context.Context, key tptypes.CallKey, cause string) error {
	f.key = key
	f.cause = cause
	return f.err
}

func (f *fakeCallService) Transfer(_ context.Context, key tptypes.CallKey, req tpcontrol.TransferRequest) (tpcontrol.TransferResult, error) {
	f.key = key
	f.transferReq = req
	f.actions = append(f.actions, "transfer")
	result := tpcontrol.TransferResult{
		CallID:      key.ID,
		Node:        key.Node,
		SourceLegID: req.SourceLegID,
	}
	if req.TransferMode == "device" {
		result.AnchorLegID = "leg-anchor"
		result.ConnectID = "connect-1"
	} else {
		result.TargetLegID = req.SourceLegID
	}
	return result, f.err
}

func (f *fakeCallService) HoldLeg(_ context.Context, key tptypes.CallKey, legID string) error {
	f.key = key
	f.actions = append(f.actions, "hold:"+legID)
	return f.err
}

func (f *fakeCallService) SendDTMFLeg(_ context.Context, key tptypes.CallKey, legID string, req tpcontrol.DTMFRequest) error {
	f.key = key
	f.dtmfReq = req
	f.actions = append(f.actions, "dtmf:"+legID)
	return f.err
}

func (f *fakeCallService) UnholdLeg(_ context.Context, key tptypes.CallKey, legID string) error {
	f.key = key
	f.actions = append(f.actions, "unhold:"+legID)
	return f.err
}

func (f *fakeCallService) MuteLeg(_ context.Context, key tptypes.CallKey, legID string) error {
	f.key = key
	f.actions = append(f.actions, "mute:"+legID)
	return f.err
}

func (f *fakeCallService) UnmuteLeg(_ context.Context, key tptypes.CallKey, legID string) error {
	f.key = key
	f.actions = append(f.actions, "unmute:"+legID)
	return f.err
}

func TestHangupAPI(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", "leg-1")
	e.Set("variable_cc_call_id", "call-hangup")
	e.Set("variable_cc_domain", "example.com")
	mgr.HandleEvent(e)

	svc := &fakeCallService{}
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr, Service: svc})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/calls/call-hangup/hangup?node=fs1&cause=USER_BUSY", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("hangup status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.key != (tptypes.CallKey{Node: "fs1", ID: "call-hangup"}) {
		t.Fatalf("unexpected service key: %+v", svc.key)
	}
	if svc.cause != "USER_BUSY" {
		t.Fatalf("unexpected cause %q", svc.cause)
	}

	svc.err = tptypes.ErrCallNotFound
	req = httptest.NewRequest(http.MethodPost, "/api/v1/calls/call-hangup/hangup?node=fs1", nil)
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not found status %d", rec.Code)
	}
}

func TestOriginateAPI(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := &fakeCallService{}
	s := New(Deps{Config: cfg, Logger: logger, Service: svc})

	body := `{"node":"fs1","endpoint":"user/1000@example.com","caller_id_number":"2000","timeout_seconds":30,"vars":{"x":"y"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/calls", strings.NewReader(body))
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("originate status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.originateReq.Node != "fs1" || svc.originateReq.Endpoint != "user/1000@example.com" {
		t.Fatalf("unexpected originate request: %+v", svc.originateReq)
	}
	if svc.originateReq.Domain != testDomain || svc.originateReq.DeviceNumber != "1001" {
		t.Fatalf("domain/extension defaults not applied: %+v", svc.originateReq)
	}
	if !strings.Contains(rec.Body.String(), `"call_id":"generated-call-id"`) {
		t.Fatalf("unexpected originate body %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/calls", strings.NewReader(`{"endpoint":`))
	req = authorizeTestRequest(req, testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid body status %d", rec.Code)
	}
}

func TestTransferAndSimpleControls(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", "leg-1")
	e.Set("variable_cc_call_id", "call-control")
	e.Set("variable_cc_domain", "example.com")
	mgr.HandleEvent(e)

	svc := &fakeCallService{}
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr, Service: svc})
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req = authorizeTestRequest(req, testDomain)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := post("/api/v1/calls/call-control/transfer", `{"target":"2000","context":"default","transfer_mode":"dialplan","source_leg_id":"leg-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("transfer status %d: %s", rec.Code, rec.Body.String())
	}
	if svc.transferReq.Target != "2000" || svc.transferReq.TransferMode != "dialplan" || svc.transferReq.SourceLegID != "leg-1" {
		t.Fatalf("unexpected transfer request: %+v", svc.transferReq)
	}
	if !strings.Contains(rec.Body.String(), `"source_leg_id":"leg-1"`) {
		t.Fatalf("transfer response missing source leg: %s", rec.Body.String())
	}

	for _, action := range []string{"hold", "unhold", "mute", "unmute"} {
		rec = post("/api/v1/calls/call-control/legs/leg-1/"+action, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status %d: %s", action, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"leg_id":"leg-1"`) {
			t.Fatalf("%s response missing leg id: %s", action, rec.Body.String())
		}
	}
	want := []string{"transfer", "hold:leg-1", "unhold:leg-1", "mute:leg-1", "unmute:leg-1"}
	oldHold := post("/api/v1/calls/call-control/hold", "")
	if oldHold.Code != http.StatusNotFound {
		t.Fatalf("ambiguous old hold route status %d, want 404", oldHold.Code)
	}
	if len(svc.actions) != len(want) {
		t.Fatalf("actions = %v, want %v", svc.actions, want)
	}
	for i := range want {
		if svc.actions[i] != want[i] {
			t.Fatalf("actions = %v, want %v", svc.actions, want)
		}
	}
}

func TestDebugAndFSXMLAreGated(t *testing.T) {
	cfg := config.Default()
	s := New(Deps{Config: cfg})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/esl/api", nil)
	req = authorizeTestRequest(req, testDomain)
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

var _ CallRuntime = (*tpruntime.Manager)(nil)

func TestServerCallDependenciesArePorts(t *testing.T) {
	depsType := reflect.TypeOf(Deps{})
	for _, name := range []string{"Calls"} {
		field, ok := depsType.FieldByName(name)
		if !ok || field.Type.Kind() != reflect.Interface {
			t.Fatalf("Deps.%s must be an interface port, got %v", name, field.Type)
		}
	}
	serverType := reflect.TypeOf(Server{})
	for _, name := range []string{"calls", "agents", "registrations"} {
		field, ok := serverType.FieldByName(name)
		if !ok || field.Type.Kind() != reflect.Interface {
			t.Fatalf("Server.%s must be an interface port, got %v", name, field.Type)
		}
	}
}
