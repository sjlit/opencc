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
