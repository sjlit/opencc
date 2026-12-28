package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/identity"
)

type fakeAuthService struct {
	user               *identity.User
	pair               auth.TokenPair
	principal          auth.Principal
	principalErr       error
	loginErr           error
	refreshErr         error
	logoutID           string
	changeErr          error
	changedOld         string
	changedNew         string
	revokedUser        uint64
	invalidatedUser    uint64
	invalidatedRole    uint64
	logoutRefreshToken string
}

func (f *fakeAuthService) Middleware(next http.Handler) http.Handler { return next }

func (f *fakeAuthService) Login(context.Context, string, string, auth.SessionMeta) (*identity.User, auth.TokenPair, error) {
	return f.user, f.pair, f.loginErr
}

func (f *fakeAuthService) Refresh(context.Context, string) (*identity.User, auth.TokenPair, error) {
	return f.user, f.pair, f.refreshErr
}

func (f *fakeAuthService) Authenticate(context.Context, string) (auth.Principal, error) {
	return auth.Principal{}, nil
}

func (f *fakeAuthService) PrincipalBySession(context.Context, string) (auth.Principal, error) {
	if f.principalErr != nil {
		return auth.Principal{}, f.principalErr
	}
	return f.principal, nil
}

func (f *fakeAuthService) Logout(_ context.Context, sessionID string) error {
	f.logoutID = sessionID
	return nil
}

func (f *fakeAuthService) LogoutRefreshToken(_ context.Context, refreshToken string) error {
	f.logoutRefreshToken = refreshToken
	return nil
}

func (f *fakeAuthService) ChangePassword(_ context.Context, _ uint64, _ string, oldPassword, newPassword string) error {
	f.changedOld = oldPassword
	f.changedNew = newPassword
	return f.changeErr
}

func (f *fakeAuthService) RevokeUserSessions(_ context.Context, userID uint64, _ string) error {
	f.revokedUser = userID
	return nil
}

func (f *fakeAuthService) InvalidateUser(userID uint64) {
	f.invalidatedUser = userID
}

func (f *fakeAuthService) InvalidateRole(roleID uint64) {
	f.invalidatedRole = roleID
}

func newAuthTestServer(svc AuthService) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Auth: svc})
}

func TestLoginHandler(t *testing.T) {
	user := &identity.User{
		ID: 1, Domain: testDomain, Username: "alice", DisplayName: "Alice",
		RoleID: 1, RoleCode: "agent", RoleName: "agent", PrimaryDeviceNumber: "1001", Enabled: true,
	}
	svc := &fakeAuthService{
		user: user,
		pair: auth.TokenPair{
			AccessToken: "access", TokenType: "Bearer", ExpiresIn: 900,
			RefreshToken: "refresh", RefreshExpiresIn: 3600,
		},
	}
	s := newAuthTestServer(svc)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"alice","password":"Pwd#12345"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing no-store header: %v", rec.Header())
	}
	body := rec.Body.String()
	for _, want := range []string{`"access_token":"access"`, `"refresh_token":"refresh"`, `"username":"alice"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("login body missing %s: %s", want, body)
		}
	}

	svc.loginErr = auth.ErrInvalidCredentials
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"alice","password":"bad"}`))
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "INVALID_CREDENTIALS") {
		t.Fatalf("invalid login status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRefreshHandler(t *testing.T) {
	svc := &fakeAuthService{
		user: &identity.User{ID: 1, Domain: testDomain, Username: "alice", RoleID: 3, RoleCode: "agent", RoleName: "agent", Enabled: true},
		pair: auth.TokenPair{AccessToken: "new-access", TokenType: "Bearer", RefreshToken: "new-refresh"},
	}
	s := newAuthTestServer(svc)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", strings.NewReader(`{"refresh_token":"old"}`))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access_token":"new-access"`) {
		t.Fatalf("refresh status=%d body=%s", rec.Code, rec.Body.String())
	}

	svc.refreshErr = auth.ErrInvalidRefreshToken
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", strings.NewReader(`{"refresh_token":"bad"}`))
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "INVALID_REFRESH_TOKEN") {
		t.Fatalf("invalid refresh status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMeLogoutPassword(t *testing.T) {
	svc := &fakeAuthService{}
	s := newAuthTestServer(svc)

	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil), testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"tester"`) {
		t.Fatalf("me status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil), testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.logoutID != "test-session" {
		t.Fatalf("logout session = %q", svc.logoutID)
	}

	req = authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/auth/password",
		strings.NewReader(`{"old_password":"old","new_password":"NewPwd#123"}`)), testDomain)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("password status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.changedOld != "old" || svc.changedNew != "NewPwd#123" {
		t.Fatalf("unexpected password change: %q %q", svc.changedOld, svc.changedNew)
	}
}
