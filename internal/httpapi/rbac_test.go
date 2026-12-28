package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/routing"
)

func TestRoleRestrictions(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	devices := newFakeDeviceStore()
	devices.devices[deviceKey(testDomain, "1001")] = routing.Device{Domain: testDomain, Number: "1001", Enabled: true}
	s := New(Deps{
		Config:        cfg,
		Logger:        logger,
		Devices:       devices,
		DeviceControl: &fakeDeviceService{},
		Monitors:      &fakeMonitorService{},
		Queues:        newQueueTestService(newFakeQueueStore(), nil, nil),
	})

	do := func(method, path, role, extension string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req = authorizeTestRequestWith(req, testDomain, role, extension)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	cases := []struct {
		name   string
		method string
		path   string
		role   string
		ext    string
		status int
	}{
		{"agent cannot list devices", http.MethodGet, "/api/v1/devices", "agent", "1001", http.StatusForbidden},
		{"supervisor cannot create devices", http.MethodPost, "/api/v1/devices", "supervisor", "1001", http.StatusForbidden},
		{"supervisor can read explicit extension", http.MethodGet, "/api/v1/devices/1001", "supervisor", "1001", http.StatusOK},
		{"agent cannot list monitors", http.MethodGet, "/api/v1/monitors", "agent", "1001", http.StatusForbidden},
		{"supervisor can list monitors", http.MethodGet, "/api/v1/monitors", "supervisor", "1001", http.StatusOK},
		{"agent can read own extension", http.MethodGet, "/api/v1/me/device", "agent", "1001", http.StatusOK},
		{"agent can login own agent", http.MethodPost, "/api/v1/me/agent/login", "agent", "1001", http.StatusOK},
		{"agent cannot list queues", http.MethodGet, "/api/v1/queues", "agent", "1001", http.StatusForbidden},
		{"agent cannot list calls", http.MethodGet, "/api/v1/calls", "agent", "1001", http.StatusForbidden},
		{"agent cannot reload config", http.MethodPost, "/api/v1/system/config/reload", "agent", "1001", http.StatusForbidden},
	}
	for _, tc := range cases {
		rec := do(tc.method, tc.path, tc.role, tc.ext)
		if rec.Code != tc.status {
			t.Fatalf("%s: status = %d, want %d: %s", tc.name, rec.Code, tc.status, rec.Body.String())
		}
	}
}
