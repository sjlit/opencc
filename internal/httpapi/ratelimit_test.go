package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/auth"
)

func TestRateLimiterBurstAndRefill(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	limiter := newRateLimiter()
	limiter.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		ok, _ := limiter.allow("k", 60, 3)
		if !ok {
			t.Fatalf("request %d should be allowed", i)
		}
	}
	ok, retry := limiter.allow("k", 60, 3)
	if ok || retry <= 0 {
		t.Fatalf("expected denial with retry hint, got ok=%v retry=%v", ok, retry)
	}

	now = now.Add(time.Second)
	ok, _ = limiter.allow("k", 60, 3)
	if !ok {
		t.Fatal("one second should refill one token at 60/min")
	}
}

func TestRateLimiterDisabledAndReset(t *testing.T) {
	limiter := newRateLimiter()
	if ok, _ := limiter.allow("k", 0, 1); !ok {
		t.Fatal("zero rate must disable the limiter")
	}
	ok, _ := limiter.allow("k", 1, 1)
	if !ok {
		t.Fatal("first request should pass")
	}
	if ok, _ := limiter.allow("k", 1, 1); ok {
		t.Fatal("second request should be denied")
	}
	limiter.reset("k")
	if ok, _ := limiter.allow("k", 1, 1); !ok {
		t.Fatal("reset should restore a full bucket")
	}
}

func TestClientIPResolution(t *testing.T) {
	server := &Server{trustedProxies: parseTrustedProxies([]string{
		"10.0.0.0/8",
		"192.0.2.5",
		"2001:db8::/32",
	})}
	tests := []struct {
		name   string
		remote string
		xff    string
		want   string
	}{
		{name: "direct peer ignores forwarded", remote: "203.0.113.9:1234", xff: "198.51.100.1", want: "203.0.113.9"},
		{name: "trusted proxy single hop", remote: "10.1.2.3:1234", xff: "198.51.100.1", want: "198.51.100.1"},
		{name: "trusted proxy chain", remote: "10.1.2.3:1234", xff: "203.0.113.7, 198.51.100.1, 10.2.3.4", want: "198.51.100.1"},
		{name: "rightmost untrusted wins", remote: "10.1.2.3:1234", xff: "203.0.113.7, 198.51.100.1", want: "198.51.100.1"},
		{name: "malformed chain falls back", remote: "10.1.2.3:1234", xff: "not-an-ip", want: "10.1.2.3"},
		{name: "no forwarded header", remote: "10.1.2.3:1234", want: "10.1.2.3"},
		{name: "ipv6 proxy", remote: "[2001:db8::1]:1234", xff: "[2001:db9::9]:5060", want: "2001:db9::9"},
		{name: "bare trusted ipv4", remote: "192.0.2.5:1234", xff: "198.51.100.1", want: "198.51.100.1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = test.remote
			if test.xff != "" {
				req.Header.Set("X-Forwarded-For", test.xff)
			}
			if got := server.clientIP(req); got != test.want {
				t.Fatalf("clientIP = %q, want %q", got, test.want)
			}
		})
	}
}

func TestLoginRateLimit(t *testing.T) {
	svc := &fakeAuthService{loginErr: auth.ErrInvalidCredentials}
	s := newAuthTestServer(svc)

	body := `{"username":"alice","password":"wrong"}`
	var last *httptest.ResponseRecorder
	for i := 0; i < 6; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		last = httptest.NewRecorder()
		s.Handler().ServeHTTP(last, req)
	}
	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after burst, got %d: %s", last.Code, last.Body.String())
	}
	if last.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
}
