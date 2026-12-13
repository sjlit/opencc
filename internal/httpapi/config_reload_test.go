package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type fakeConfigSnapshot struct {
	reloadErr error
	status    store.SnapshotStatus
	current   *store.ConfigSnapshot
}

func (f *fakeConfigSnapshot) Reload(context.Context) error { return f.reloadErr }
func (f *fakeConfigSnapshot) Status() store.SnapshotStatus { return f.status }
func (f *fakeConfigSnapshot) Current() *store.ConfigSnapshot {
	if f.current != nil {
		return f.current
	}
	return &store.ConfigSnapshot{Generation: f.status.Generation}
}

type fakeGatewayReloader struct {
	profiles []string
	kills    int
}

func (f *fakeGatewayReloader) RequestGateway(profile string) {
	f.profiles = append(f.profiles, profile)
}

func (f *fakeGatewayReloader) RequestKillGateway(string, string) {
	f.kills++
}

func TestConfigReloadPendingResponse(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	snapshot := &fakeConfigSnapshot{reloadErr: context.DeadlineExceeded}
	s := New(Deps{Config: cfg, Logger: logger, ConfigSnapshot: snapshot})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/config/reload", nil)
	if s.reloadSnapshotOrPending(rec, req) {
		t.Fatal("expected reload failure")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "CONFIG_APPLIED_RELOAD_PENDING") ||
		!strings.Contains(rec.Body.String(), `"applied":true`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestConfigStatusExposesReloadFailure(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	attempt := time.Unix(1_700_000_000, 0)
	snapshot := &fakeConfigSnapshot{status: store.SnapshotStatus{
		Generation:             3,
		LastAttemptAt:          attempt,
		LastError:              "database is down",
		ConsecutiveFailures:    2,
		Stale:                  true,
		RecoveryPending:        true,
		RecoveryBaseGeneration: 2,
		LastRecoveryError:      "recovery callback panicked",
	}}
	s := New(Deps{Config: cfg, Logger: logger, ConfigSnapshot: snapshot})

	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/system/config/status", nil), testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"generation":3`,
		`"last_error":"database is down"`,
		`"consecutive_failures":2`,
		`"stale":true`,
		`"recovery_pending":true`,
		`"recovery_base_generation":2`,
		`"last_recovery_error":"recovery callback panicked"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestConfigReloadEndpointDoesNotRequestGatewayOnFailure(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	snapshot := &fakeConfigSnapshot{reloadErr: context.DeadlineExceeded}
	gateways := &fakeGatewayReloader{}
	s := New(Deps{Config: cfg, Logger: logger, ConfigSnapshot: snapshot, GatewayReloader: gateways})

	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/system/config/reload",
		strings.NewReader(`{"scope":"gateway","profile":"default"}`)), testDomain)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(gateways.profiles) != 0 {
		t.Fatalf("gateway reload requested after failed snapshot: %v", gateways.profiles)
	}
}

func TestConfigReloadRefreshesQueues(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	snapshot := &fakeConfigSnapshot{current: &store.ConfigSnapshot{Generation: 7}}
	reloader := &fakeQueueReloader{}
	gateways := &fakeGatewayReloader{}
	s := New(Deps{
		Config: cfg, Logger: logger, ConfigSnapshot: snapshot,
		GatewayReloader: gateways, ACD: reloader,
	})

	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/system/config/reload",
		strings.NewReader(`{"scope":"all","profile":"default"}`)), testDomain)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if reloader.reloadAlls != 1 {
		t.Fatalf("ReloadAll calls = %d, want 1", reloader.reloadAlls)
	}
	if reloader.lastGen != 7 {
		t.Fatalf("ReloadAll generation = %d, want snapshot generation 7", reloader.lastGen)
	}
}
