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
)

func TestSystemNodesRoleAccess(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger, Nodes: esl.NewNodeManager(1)})

	do := func(role string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/nodes", nil)
		req = authorizeTestRequestWith(req, testDomain, role, "1001")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	for _, role := range []string{"admin", "supervisor"} {
		rec := do(role)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s nodes status = %d: %s", role, rec.Code, rec.Body.String())
		}
		var body struct {
			Nodes []struct {
				Name      string `json:"name"`
				Connected bool   `json:"connected"`
			} `json:"nodes"`
		}
		if err := decodeAPIData(t, rec, &body); err != nil {
			t.Fatalf("%s nodes decode: %v", role, err)
		}
		if body.Nodes == nil {
			t.Fatalf("%s nodes must be an array, got %s", role, rec.Body.String())
		}
	}

	if rec := do("agent"); rec.Code != http.StatusForbidden {
		t.Fatalf("agent nodes status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReadyReportsRecoveringNode(t *testing.T) {
	ready := false
	s := New(Deps{
		Config:    config.Default(),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		NodeReady: func() bool { return ready },
	})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "NODE_RECOVERING") {
		t.Fatalf("ready while recovering = %d %s", rec.Code, rec.Body.String())
	}
	ready = true
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ready after recovery = %d %s", rec.Code, rec.Body.String())
	}
}
