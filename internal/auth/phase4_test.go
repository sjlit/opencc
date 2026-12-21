package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPublicAuthPathsPhase4(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodPost, "/api/v1/auth/console/login", true},
		{http.MethodPost, "/api/v1/auth/console/refresh", true},
		{http.MethodPost, "/api/v1/auth/console/logout", true},
		{http.MethodGet, "/api/v1/recordings/rec-1/stream", true},
		{http.MethodHead, "/api/v1/recordings/rec-1/stream", true},
		{http.MethodPost, "/api/v1/recordings/rec-1/stream", false},
		{http.MethodGet, "/api/v1/recordings/rec-1", false},
		{http.MethodGet, "/api/v1/recordings//stream", false},
		{http.MethodGet, "/api/v1/recordings/rec-1/other", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := isPublicAuthPath(req); got != tc.want {
			t.Errorf("%s %s = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
