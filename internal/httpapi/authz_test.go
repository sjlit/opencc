package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/routing"
)

func TestPermissionPoliciesSeparateSharedActions(t *testing.T) {
	cfg := config.Default()
	devices := newFakeDeviceStore()
	devices.devices[deviceKey(testDomain, "1001")] = routing.Device{Domain: testDomain, Number: "1001", Enabled: true}
	monitors := newFakeMonitorService()
	s := New(Deps{Config: cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Devices: devices, Monitors: monitors})

	do := func(method, path, body string, perms map[string]struct{}) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = authorizeTestRequestWithPermissions(req, testDomain, perms, "custom", "1001")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	listenOnly := map[string]struct{}{"monitor.listen": {}, "monitor.agent.view": {}, "monitor.call.view": {}}
	body := `{"supervisor_device_number":"1001","target_device_number":"1002"}`
	if rec := do(http.MethodPost, "/api/v1/monitors/listen", body, listenOnly); rec.Code != http.StatusAccepted {
		t.Fatalf("listen status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/monitors/whisper", body, listenOnly); rec.Code != http.StatusForbidden {
		t.Fatalf("whisper without permission status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/monitors/whisper", body, map[string]struct{}{"monitor.whisper": {}}); rec.Code != http.StatusAccepted {
		t.Fatalf("whisper with permission status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/monitors/m-1/stop", "", listenOnly); rec.Code != http.StatusForbidden {
		t.Fatalf("stop without permission status = %d: %s", rec.Code, rec.Body.String())
	}

	// Page view grants the shared read but never the write action.
	viewOnly := map[string]struct{}{"setting.device.view": {}}
	if rec := do(http.MethodGet, "/api/v1/devices", "", viewOnly); rec.Code != http.StatusOK {
		t.Fatalf("device read status = %d: %s", rec.Code, rec.Body.String())
	}
	deviceBody := `{"number":"1099","password":"Pwd#1099","call_timeout":30,"user_context":"default"}`
	if rec := do(http.MethodPost, "/api/v1/devices", deviceBody, viewOnly); rec.Code != http.StatusForbidden {
		t.Fatalf("device create without action status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestOrganizationRoutesRequirePermissions(t *testing.T) {
	s := New(Deps{Config: config.Default(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Users: newFakeUserStore()})
	do := func(method, path string, perms map[string]struct{}) int {
		req := httptest.NewRequest(method, path, nil)
		req = authorizeTestRequestWithPermissions(req, testDomain, perms, "custom", "")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := do(http.MethodGet, "/api/v1/users", map[string]struct{}{"monitor.agent.view": {}}); code != http.StatusForbidden {
		t.Fatalf("users without organize.user.view status = %d", code)
	}
	if code := do(http.MethodGet, "/api/v1/users", map[string]struct{}{"organize.user.view": {}}); code != http.StatusOK {
		t.Fatalf("users with organize.user.view status = %d", code)
	}
	if code := do(http.MethodPost, "/api/v1/users", map[string]struct{}{"organize.user.view": {}}); code != http.StatusForbidden {
		t.Fatalf("users create without action status = %d", code)
	}
	if code := do(http.MethodGet, "/api/v1/audit-logs", map[string]struct{}{"system.audit-log.view": {}}); code != http.StatusServiceUnavailable {
		t.Fatalf("audit read with permission status = %d", code)
	}
}

func TestSharedNodeReadAndQueueMembersPermissions(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{
		Config: cfg,
		Logger: logger,
		Nodes:  esl.NewNodeManager(1),
		Queues: newQueueTestService(newFakeQueueStore(), nil, nil),
	})
	do := func(method, path, body string, perms map[string]struct{}) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = authorizeTestRequestWithPermissions(req, testDomain, perms, "custom", "")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodGet, "/api/v1/system/nodes", "", map[string]struct{}{"monitor.call.view": {}}); rec.Code != http.StatusOK {
		t.Fatalf("monitor.call.view system nodes status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/v1/system/nodes", "", map[string]struct{}{"setting.device.view": {}}); rec.Code != http.StatusForbidden {
		t.Fatalf("unrelated view system nodes status = %d: %s", rec.Code, rec.Body.String())
	}

	// Queue member changes share the queue edit permission; the removed
	// setting.queue.members code must not grant access.
	body := `{"members":[],"revision":1}`
	if rec := do(http.MethodPut, "/api/v1/queues/missing/members", body, map[string]struct{}{"setting.queue.members": {}}); rec.Code != http.StatusForbidden {
		t.Fatalf("legacy queue members permission status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, "/api/v1/queues/missing/members", body, map[string]struct{}{"setting.queue.edit": {}}); rec.Code == http.StatusForbidden {
		t.Fatalf("setting.queue.edit should pass permission check: %s", rec.Body.String())
	}
}
