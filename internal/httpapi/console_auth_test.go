package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/identity"
)

func TestConsoleCookieLoginRefreshLogout(t *testing.T) {
	user := &identity.User{
		ID: 1, Domain: testDomain, Username: "alice", DisplayName: "Alice",
		RoleID: 1, RoleCode: "admin", RoleName: "admin", PrimaryDeviceNumber: "1001", Enabled: true,
	}
	svc := &fakeAuthService{
		user: user,
		pair: auth.TokenPair{
			AccessToken: "access-1", TokenType: "Bearer", ExpiresIn: 900,
			RefreshToken: "refresh-1", RefreshExpiresIn: 3600,
		},
	}
	server := newAuthTestServer(svc)

	login := func(cookie string) *httptest.ResponseRecorder {
		var body string
		if cookie == "" {
			body = `{"username":"alice","password":"Pwd#12345"}`
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://example.com")
		req.Host = "example.com"
		req.RemoteAddr = "192.0.2.1:1234"
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
	}

	rec := login("")
	if rec.Code != http.StatusOK {
		t.Fatalf("console login status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "refresh_token") {
		t.Fatalf("console login response must not expose refresh_token: %s", rec.Body.String())
	}
	var loginBody struct {
		AccessToken string           `json:"access_token"`
		User        authUserResponse `json:"user"`
	}
	if err := decodeAPIData(t, rec, &loginBody); err != nil {
		t.Fatal(err)
	}
	if loginBody.AccessToken != "access-1" || loginBody.User.Username != "alice" {
		t.Fatalf("unexpected login body: %+v", loginBody)
	}
	cookies := rec.Result().Cookies()
	var refresh *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == consoleRefreshCookie {
			refresh = cookie
		}
	}
	if refresh == nil {
		t.Fatal("missing refresh cookie")
	}
	if refresh.Value != "refresh-1" || !refresh.HttpOnly || refresh.SameSite != http.SameSiteStrictMode ||
		refresh.Path != "/api/v1/auth/console" || refresh.Secure {
		t.Fatalf("unexpected refresh cookie: %+v", refresh)
	}

	// Cross-origin login is rejected.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/login", strings.NewReader(`{"username":"alice","password":"Pwd#12345"}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login status=%d", rec.Code)
	}

	// Refresh reads the HttpOnly cookie and rotates it.
	svc.pair = auth.TokenPair{
		AccessToken: "access-2", TokenType: "Bearer", ExpiresIn: 900,
		RefreshToken: "refresh-2", RefreshExpiresIn: 3600,
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/refresh", nil)
	req.AddCookie(&http.Cookie{Name: consoleRefreshCookie, Value: "refresh-1"})
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access_token":"access-2"`) ||
		strings.Contains(rec.Body.String(), "refresh-2") {
		t.Fatalf("console refresh: %d %s", rec.Code, rec.Body.String())
	}
	var rotated *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == consoleRefreshCookie {
			rotated = cookie
		}
	}
	if rotated == nil || rotated.Value != "refresh-2" || !rotated.HttpOnly {
		t.Fatalf("rotated cookie = %+v", rotated)
	}

	// Missing/invalid cookie clears the cookie and returns 401.
	svc.refreshErr = auth.ErrInvalidRefreshToken
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/refresh", nil)
	req.AddCookie(&http.Cookie{Name: consoleRefreshCookie, Value: "bad"})
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "INVALID_REFRESH_TOKEN") {
		t.Fatalf("invalid refresh: %d %s", rec.Code, rec.Body.String())
	}
	var cleared *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == consoleRefreshCookie {
			cleared = cookie
		}
	}
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Expires.After(time.Now()) {
		t.Fatalf("invalid refresh cookie was not cleared: %+v", cleared)
	}

	// Secure mode adds Secure to the cookie.
	svc.refreshErr = nil
	server.cfg.Auth.ConsoleCookie.Secure = "true"
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/refresh", nil)
	req.AddCookie(&http.Cookie{Name: consoleRefreshCookie, Value: "refresh-2"})
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	var secureCookie *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == consoleRefreshCookie {
			secureCookie = cookie
		}
	}
	if secureCookie == nil || !secureCookie.Secure {
		t.Fatalf("secure cookie = %+v", secureCookie)
	}

	// Logout clears the cookie and revokes the session from the refresh cookie
	// even without a Bearer token.
	svc.logoutRefreshToken = ""
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/logout", nil)
	req.AddCookie(&http.Cookie{Name: consoleRefreshCookie, Value: "refresh-2"})
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("console logout status=%d body=%s", rec.Code, rec.Body.String())
	}
	var logoutCookie *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == consoleRefreshCookie {
			logoutCookie = cookie
		}
	}
	if logoutCookie == nil || logoutCookie.MaxAge >= 0 {
		t.Fatalf("logout cookie = %+v", logoutCookie)
	}
	if svc.logoutRefreshToken != "refresh-2" {
		t.Fatalf("cookie session was not revoked: %q", svc.logoutRefreshToken)
	}
}

func TestConsoleAllowedOriginsAndTrustedForwardedHost(t *testing.T) {
	user := &identity.User{
		ID: 1, Domain: testDomain, Username: "alice", DisplayName: "Alice",
		RoleID: 1, RoleCode: "admin", RoleName: "admin", Enabled: true,
	}
	svc := &fakeAuthService{
		user: user,
		pair: auth.TokenPair{AccessToken: "access", TokenType: "Bearer", ExpiresIn: 900, RefreshToken: "refresh", RefreshExpiresIn: 3600},
	}
	cfg := config.Default()
	cfg.Auth.ConsoleCookie.AllowedOrigins = []string{"https://console.example.com"}
	server := New(Deps{Config: cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: svc})

	postLogin := func(origin, host, remote string, forwardedHost string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/login", strings.NewReader(`{"username":"alice","password":"Pwd#12345"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Host = host
		req.RemoteAddr = remote
		if forwardedHost != "" {
			req.Header.Set("X-Forwarded-Host", forwardedHost)
		}
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if got := postLogin("https://console.example.com", "internal:32180", "198.51.100.1:1234", ""); got != http.StatusOK {
		t.Fatalf("allowed origin rejected: %d", got)
	}
	if got := postLogin("https://evil.example.com", "internal:32180", "198.51.100.1:1234", ""); got != http.StatusForbidden {
		t.Fatalf("unknown origin accepted: %d", got)
	}
	// X-Forwarded-Host is ignored from an untrusted peer.
	if got := postLogin("http://public.example.com", "internal:32180", "198.51.100.1:1234", "public.example.com"); got != http.StatusForbidden {
		t.Fatalf("untrusted forwarded host accepted: %d", got)
	}
	server2 := New(Deps{
		Config: func() *config.Config {
			cfg := config.Default()
			cfg.HTTP.TrustedProxies = []string{"10.0.0.0/8"}
			return cfg
		}(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:   svc,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/login", strings.NewReader(`{"username":"alice","password":"Pwd#12345"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://public.example.com")
	req.Header.Set("X-Forwarded-Host", "public.example.com")
	req.Host = "internal:32180"
	req.RemoteAddr = "10.1.2.3:4567"
	rec := httptest.NewRecorder()
	server2.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("trusted forwarded host rejected: %d %s", rec.Code, rec.Body.String())
	}
}

func TestConsoleSecurityHeadersCSP(t *testing.T) {
	server := consoleTestServer(t)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, fragment := range []string{"default-src 'self'", "script-src 'self'", "object-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, fragment) {
			t.Fatalf("CSP missing %q: %q", fragment, csp)
		}
	}
	if policy := rec.Header().Get("Permissions-Policy"); !strings.Contains(policy, "microphone=()") {
		t.Fatalf("Permissions-Policy = %q", policy)
	}
}

func TestConsoleRefreshMissingCookieDoesNotConsumeRateLimit(t *testing.T) {
	user := &identity.User{
		ID: 1, Domain: testDomain, Username: "alice", RoleID: 1, RoleCode: "admin", RoleName: "admin", Enabled: true,
	}
	svc := &fakeAuthService{
		user: user,
		pair: auth.TokenPair{
			AccessToken: "access", TokenType: "Bearer", ExpiresIn: 900,
			RefreshToken: "refresh-new", RefreshExpiresIn: 3600,
		},
	}
	server := newAuthTestServer(svc)
	server.cfg.Auth.LoginRateLimit.RefreshPerIPPerMinute = 1
	server.cfg.Auth.LoginRateLimit.Burst = 1

	// Repeated no-cookie refreshes are plain 401s and must not drain the
	// refresh bucket for clients that actually have a session.
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/refresh", nil)
		req.Header.Set("Origin", "http://example.com")
		req.Host = "example.com"
		req.RemoteAddr = "192.0.2.1:1234"
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("no-cookie refresh #%d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/console/refresh", nil)
	req.AddCookie(&http.Cookie{Name: consoleRefreshCookie, Value: "refresh-1"})
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	req.RemoteAddr = "192.0.2.1:1234"
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access_token":"access"`) {
		t.Fatalf("valid refresh status=%d body=%s", rec.Code, rec.Body.String())
	}
}
