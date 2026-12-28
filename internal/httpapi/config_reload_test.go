package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configstate"
)

type fakeConfigController struct {
	status   configstate.ConfigStatus
	current  *configstate.ConfigSnapshot
	notifies int
}

func (f *fakeConfigController) Notify() { f.notifies++ }
func (f *fakeConfigController) Status() configstate.ConfigStatus {
	return f.status
}
func (f *fakeConfigController) Current() *configstate.ConfigSnapshot {
	return f.current
}

func TestConfigReloadRequestsReconcile(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	controller := &fakeConfigController{}
	s := New(Deps{Config: cfg, Logger: logger, ConfigController: controller})

	rec := httptest.NewRecorder()
	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/system/config/reload", nil), testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"result":"reconcile_requested"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	if controller.notifies != 1 {
		t.Fatalf("notifies = %d, want 1", controller.notifies)
	}
}

func TestConfigStatusExposesConvergenceState(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	attempt := time.Unix(1_700_000_000, 0)
	controller := &fakeConfigController{status: configstate.ConfigStatus{
		Generation:                3,
		RoutingGeneration:         3,
		QueuesAppliedGeneration:   2,
		GatewaysAppliedGeneration: 1,
		Pending:                   true,
		LastAttemptAt:             attempt,
		LastError:                 "database is down",
		ConsecutiveFailures:       2,
		Devices:                   5,
		InboundRoutes:             2,
		Trunks:                    1,
		OutboundRoutes:            4,
		Queues:                    3,
	}}
	s := New(Deps{Config: cfg, Logger: logger, ConfigController: controller})

	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/system/config/status", nil), testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"generation":3`,
		`"routing_generation":3`,
		`"queues_applied_generation":2`,
		`"gateways_applied_generation":1`,
		`"pending":true`,
		`"last_error":"database is down"`,
		`"consecutive_failures":2`,
		`"device_count":5`,
		`"queue_count":3`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestConfigUnavailableWithoutController(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger})
	rec := httptest.NewRecorder()
	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/system/config/status", nil), testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}
