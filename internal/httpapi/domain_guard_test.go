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
	"github.com/sjlit/opencc/internal/identity"
)

func TestOriginateRejectsReservedVarsAndForeignUser(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	users := newFakeUserStore()
	if err := users.CreateUser(context.Background(), identity.User{
		Domain: testDomainAlt, Username: "foreign", PasswordHash: "x", RoleID: 1, RoleCode: "agent", RoleName: "agent", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	svc := &fakeCallService{}
	s := New(Deps{Config: cfg, Logger: logger, Service: svc, Users: users})
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/calls", strings.NewReader(body))
		req = authorizeTestRequest(req, testDomain)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	rec := post(`{"endpoint":"user/1000@example.com","vars":{"cc_leg_role":"agent"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved var status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = post(`{"endpoint":"user/1000@example.com","user_id":1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("foreign user status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = post(`{"endpoint":"user/1000@example.com","vars":{"cc_var_customer":"ok"}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cc_var var status = %d: %s", rec.Code, rec.Body.String())
	}
}
