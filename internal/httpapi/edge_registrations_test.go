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
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
)

func TestEdgeRegistrationPush(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	cfg := config.Default()
	cfg.Telephony.Edge.PushToken = "edge-secret"
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr})

	register := `{
		"event":"register",
		"domain":"Example.COM",
		"device_number":"1001",
		"contact":"sip:1001@203.0.113.10:5060",
		"received_from":"203.0.113.10:5060",
		"user_agent":"MicroSIP/3.21.3",
		"profile":"edge",
		"registrar":"kamailio-1",
		"expires_in_seconds":60
	}`

	req := httptest.NewRequest(http.MethodPost, "/internal/sip/registrations", strings.NewReader(register))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/sip/registrations", strings.NewReader(register))
	req.Header.Set("Authorization", "Bearer edge-secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("register status = %d: %s", rec.Code, rec.Body.String())
	}
	reg, ok := mgr.Devices().Registration("example.com", "1001")
	if !ok || !reg.Registered || reg.Registrar != "kamailio-1" || reg.NetworkPort != 5060 ||
		reg.Source != tpregistry.RegistrationSourceEdge || reg.Scope != "kamailio-1" || reg.Node != "" {
		t.Fatalf("unexpected registration: %+v ok=%v", reg, ok)
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/sip/registrations",
		strings.NewReader(`{"event":"unregister","domain":"example.com","device_number":"1001"}`))
	req.Header.Set("X-OpenCC-Edge-Token", "edge-secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unregister status = %d: %s", rec.Code, rec.Body.String())
	}
	if _, ok := mgr.Devices().Registration("example.com", "1001"); ok {
		t.Fatal("registration should be removed")
	}
}

func TestEdgeRegistrationPushCIDR(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	cfg := config.Default()
	cfg.Telephony.Edge.AllowedCIDRs = []string{"10.0.0.0/8"}
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr})

	body := `{"event":"register","domain":"example.com","device_number":"1001","expires_in_seconds":60,"registrar":"kamailio-1"}`
	req := httptest.NewRequest(http.MethodPost, "/internal/sip/registrations", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unexpected source status = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/sip/registrations", strings.NewReader(body))
	req.RemoteAddr = "10.1.2.3:1234"
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("allowed source status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestEdgeRegistrationRejectsInvalidPayload(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	cfg := config.Default()
	cfg.Telephony.Edge.PushToken = "edge-secret"
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr})

	body := `{"event":"register","domain":"bad domain","device_number":"1001","expires_in_seconds":60}`
	req := httptest.NewRequest(http.MethodPost, "/internal/sip/registrations", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer edge-secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid payload status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestEdgeRegistrationOutOfOrderPush(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()

	cfg := config.Default()
	cfg.Telephony.Edge.Gateway = "edge"
	cfg.Telephony.Edge.PushToken = "edge-secret"
	mgr.Devices().SetEdgeMode(true)
	mgr.Devices().SetRegistrationAuthority(tpregistry.RegistrationSourceEdge)
	s := New(Deps{Config: cfg, Logger: logger, Calls: mgr})

	push := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/internal/sip/registrations", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer edge-secret")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	}

	push(`{"event":"register","domain":"example.com","device_number":"1001","contact":"sip:new@203.0.113.10:5060","registrar":"kamailio-1","expires_in_seconds":120,"sip_call_id":"call-a","sip_cseq":2}`)
	push(`{"event":"register","domain":"example.com","device_number":"1001","contact":"sip:old@203.0.113.11:5060","registrar":"kamailio-1","expires_in_seconds":120,"sip_call_id":"call-a","sip_cseq":1}`)
	reg, ok := mgr.Devices().Registration("example.com", "1001")
	if !ok || reg.Contact != "sip:new@203.0.113.10:5060" || reg.CSeq != 2 {
		t.Fatalf("stale register overwrote live state: %+v ok=%v", reg, ok)
	}

	// An unregister for an older dialog must not clear the newer binding.
	push(`{"event":"unregister","domain":"example.com","device_number":"1001","registrar":"kamailio-1","sip_call_id":"call-old","sip_cseq":9}`)
	if _, ok := mgr.Devices().Registration("example.com", "1001"); !ok {
		t.Fatal("stale unregister removed the current binding")
	}
	push(`{"event":"unregister","domain":"example.com","device_number":"1001","registrar":"kamailio-1","sip_call_id":"call-a","sip_cseq":3}`)
	if _, ok := mgr.Devices().Registration("example.com", "1001"); ok {
		t.Fatal("newer unregister should remove the binding")
	}
}
