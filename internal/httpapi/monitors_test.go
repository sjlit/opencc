package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/monitorservice"
	"github.com/sjlit/opencc/internal/routing"
	tpmonitor "github.com/sjlit/opencc/internal/telephony/monitor"
)

type fakeMonitorService struct {
	mutex    sync.Mutex
	startReq tpmonitor.MonitorRequest
	state    tpmonitor.MonitorState
	err      error
	stopID   string
	mode     tpmonitor.MonitorMode
	whisper  tpmonitor.WhisperTarget
	all      bool
}

func newFakeMonitorService() *fakeMonitorService {
	return &fakeMonitorService{
		state: tpmonitor.MonitorState{
			ID:                     "monitor-1",
			Domain:                 "test.local",
			Node:                   "fs1",
			SupervisorDeviceNumber: "1001",
			TargetCallID:           "call-1",
			TargetLegID:            "leg-b",
			Mode:                   tpmonitor.MonitorListen,
			State:                  "originating",
			RequestedAt:            time.Now(),
		},
	}
}

func (f *fakeMonitorService) Start(_ context.Context, req tpmonitor.MonitorRequest) (tpmonitor.MonitorState, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.startReq = req
	if f.err != nil {
		return tpmonitor.MonitorState{}, f.err
	}
	state := f.state
	state.Mode = req.Mode
	state.WhisperTo = req.WhisperTo
	state.DTMFControl = req.DTMFControl
	return state, nil
}

func (f *fakeMonitorService) Stop(_ context.Context, domain, id string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.stopID = id
	return f.err
}

func (f *fakeMonitorService) SetMode(_ context.Context, domain, id string, mode tpmonitor.MonitorMode, whisperTo tpmonitor.WhisperTarget) (tpmonitor.MonitorState, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.mode = mode
	f.whisper = whisperTo
	if f.err != nil {
		return tpmonitor.MonitorState{}, f.err
	}
	state := f.state
	state.Mode = mode
	state.WhisperTo = whisperTo
	return state, nil
}

func (f *fakeMonitorService) Get(_ context.Context, domain, id string) (tpmonitor.MonitorState, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.err != nil {
		return tpmonitor.MonitorState{}, f.err
	}
	return f.state, nil
}

func (f *fakeMonitorService) List(_ context.Context, domain string, all bool) []tpmonitor.MonitorState {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.all = all
	return []tpmonitor.MonitorState{f.state}
}

func newMonitorTestServer(devices DeviceStore, monitors MonitorService) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{
		Config: cfg, Logger: logger, Devices: devices,
		Monitors: monitorservice.New(monitorservice.Options{Devices: devices, Control: monitors}),
	})
}

func monitorTestRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = authorizeTestRequest(req, testDomainAlt)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestMonitorCreateAPI(t *testing.T) {
	devices := newFakeDeviceStore()
	devices.devices[deviceKey("test.local", "1001")] = routing.Device{
		Domain: "test.local", Number: "1001", Enabled: true,
	}
	monitors := newFakeMonitorService()
	server := newMonitorTestServer(devices, monitors)

	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
		"/api/v1/monitors/whisper",
		`{"supervisor_device_number":"1001","target_device_number":"1002","whisper_side":"target","timeout_seconds":15}`))
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"result":"monitor_requested"`) {
		t.Fatalf("body = %s", recorder.Body.String())
	}
	req := monitors.startReq
	if req.Domain != "test.local" || req.SupervisorDeviceNumber != "1001" || req.TargetDeviceNumber != "1002" {
		t.Fatalf("unexpected request: %+v", req)
	}
	if req.Mode != tpmonitor.MonitorWhisper || req.WhisperTo != tpmonitor.WhisperTarget("target") {
		t.Fatalf("unexpected mode: %+v", req)
	}
	if !req.DTMFControl || req.Timeout != 15*time.Second {
		t.Fatalf("unexpected defaults: %+v", req)
	}
}

func TestMonitorCreateRejectsInvalidInput(t *testing.T) {
	devices := newFakeDeviceStore()
	devices.devices[deviceKey("test.local", "1001")] = routing.Device{
		Domain: "test.local", Number: "1001", Enabled: true,
	}
	monitors := newFakeMonitorService()
	server := newMonitorTestServer(devices, monitors)

	cases := []string{
		`{"supervisor_device_number":"1001"}`,
		`{"supervisor_device_number":"1001","target_device_number":"1002","target_call_id":"call-1"}`,
		`{"supervisor_device_number":"1001","target_device_number":"1002","timeout_seconds":2}`,
		`{"supervisor_device_number":"1001","target_device_number":"1002","node":"fs1"}`,
	}
	for _, body := range cases {
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
			"/api/v1/monitors/listen", body))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d response=%s", body, recorder.Code, recorder.Body.String())
		}
	}
}

func TestMonitorCreateSupervisorErrors(t *testing.T) {
	t.Run("not found", func(t *testing.T) {
		server := newMonitorTestServer(newFakeDeviceStore(), newFakeMonitorService())
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
			"/api/v1/monitors/listen",
			`{"supervisor_device_number":"9999","target_device_number":"1002"}`))
		if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "SUPERVISOR_NOT_FOUND") {
			t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("disabled", func(t *testing.T) {
		devices := newFakeDeviceStore()
		devices.devices[deviceKey("test.local", "1001")] = routing.Device{
			Domain: "test.local", Number: "1001", Enabled: false,
		}
		server := newMonitorTestServer(devices, newFakeMonitorService())
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
			"/api/v1/monitors/listen",
			`{"supervisor_device_number":"1001","target_device_number":"1002"}`))
		if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "SUPERVISOR_DISABLED") {
			t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("busy", func(t *testing.T) {
		devices := newFakeDeviceStore()
		devices.devices[deviceKey("test.local", "1001")] = routing.Device{
			Domain: "test.local", Number: "1001", Enabled: true,
		}
		monitors := newFakeMonitorService()
		monitors.err = tpmonitor.ErrMonitorSupervisorBusy
		server := newMonitorTestServer(devices, monitors)
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
			"/api/v1/monitors/listen",
			`{"supervisor_device_number":"1001","target_device_number":"1002"}`))
		if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "SUPERVISOR_BUSY") {
			t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
		}
	})
}

func TestMonitorListGetStopModeAPI(t *testing.T) {
	devices := newFakeDeviceStore()
	monitors := newFakeMonitorService()
	server := newMonitorTestServer(devices, monitors)

	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodGet,
		"/api/v1/monitors?state=all", ""))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"monitors"`) {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if !monitors.all {
		t.Fatal("state=all was not forwarded")
	}

	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodGet,
		"/api/v1/monitors/monitor-1", ""))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"id":"monitor-1"`) {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
		"/api/v1/monitors/monitor-1/stop", ""))
	if recorder.Code != http.StatusOK || monitors.stopID != "monitor-1" {
		t.Fatalf("status = %d body=%s stop=%q", recorder.Code, recorder.Body.String(), monitors.stopID)
	}

	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPut,
		"/api/v1/monitors/monitor-1/mode/whisper",
		`{"whisper_side":"peer"}`))
	if recorder.Code != http.StatusOK || monitors.mode != tpmonitor.MonitorWhisper || monitors.whisper != tpmonitor.WhisperTargetPeer {
		t.Fatalf("status = %d body=%s mode=%q whisper=%q", recorder.Code, recorder.Body.String(), monitors.mode, monitors.whisper)
	}

}

func TestMonitorErrorMapping(t *testing.T) {
	devices := newFakeDeviceStore()
	devices.devices[deviceKey("test.local", "1001")] = routing.Device{
		Domain: "test.local", Number: "1001", Enabled: true,
	}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{tpmonitor.ErrMonitorAlreadyActive, http.StatusConflict, "MONITOR_ALREADY_ACTIVE"},
		{tpmonitor.ErrMonitorTargetNotBridged, http.StatusConflict, "CALL_NOT_MONITORABLE"},
		{tpmonitor.ErrMonitorTargetNotFound, http.StatusNotFound, "TARGET_NOT_FOUND"},
		{tpmonitor.ErrMonitorDTMFDisabled, http.StatusConflict, "MONITOR_DTMF_DISABLED"},
	} {
		monitors := newFakeMonitorService()
		monitors.err = tc.err
		server := newMonitorTestServer(devices, monitors)
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
			"/api/v1/monitors/listen",
			`{"supervisor_device_number":"1001","target_device_number":"1002"}`))
		if recorder.Code != tc.status || !strings.Contains(recorder.Body.String(), tc.code) {
			t.Fatalf("%v: status = %d body=%s", tc.err, recorder.Code, recorder.Body.String())
		}
	}
}

func TestMonitorCreateDeviceStoreErrorMapping(t *testing.T) {
	devices := newFakeDeviceStore()
	devices.err = context.DeadlineExceeded
	server := newMonitorTestServer(devices, newFakeMonitorService())
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
		"/api/v1/monitors/listen",
		`{"supervisor_device_number":"1001","target_device_number":"1002"}`))
	if recorder.Code != http.StatusGatewayTimeout || !strings.Contains(recorder.Body.String(), "DEVICE_STORE_TIMEOUT") {
		t.Fatalf("timeout status = %d body=%s", recorder.Code, recorder.Body.String())
	}

	devices.err = errors.New("Error 1045: Access denied")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, monitorTestRequest(http.MethodPost,
		"/api/v1/monitors/listen",
		`{"supervisor_device_number":"1001","target_device_number":"1002"}`))
	if recorder.Code != http.StatusInternalServerError ||
		!strings.Contains(recorder.Body.String(), "DEVICE_STORE_ERROR") ||
		strings.Contains(recorder.Body.String(), "Access denied") {
		t.Fatalf("store error status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}
