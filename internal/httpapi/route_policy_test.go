package httpapi

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/authz"
)

var wildcardPathPattern = regexp.MustCompile(`\{[^}]+\}`)

func normalizeRoutePath(path string) string {
	return wildcardPathPattern.ReplaceAllString(path, "{}")
}

// TestEveryAPIRouteDeclaresAPolicy protects the explicit authorization
// strategy: every registered /api/v1 handler must either use an allow* policy
// wrapper or be listed here as an authentication-only / self-authenticated
// endpoint.
func TestEveryAPIRouteDeclaresAPolicy(t *testing.T) {
	raw, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	linePattern := regexp.MustCompile(`api\.HandleFunc\("([^"]+)",\s*(.+)$`)
	exempt := map[string]bool{
		"POST /api/v1/auth/login":                      true,
		"POST /api/v1/auth/refresh":                    true,
		"POST /api/v1/auth/console/login":              true,
		"POST /api/v1/auth/console/refresh":            true,
		"POST /api/v1/auth/console/logout":             true,
		"GET /api/v1/auth/me":                          true,
		"POST /api/v1/auth/logout":                     true,
		"POST /api/v1/auth/password":                   true,
		"GET /api/v1/version":                          true,
		"GET /api/v1/query-policies":                   true,
		"POST /api/v1/events/tickets":                  true,
		"GET /api/v1/events/ws":                        true,
		"GET /api/v1/recordings/{recording_id}/stream": true,
	}
	routePatterns := map[string]bool{}
	count := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, "api.HandleFunc(") {
			continue
		}
		match := linePattern.FindStringSubmatch(line)
		if match == nil {
			t.Fatalf("cannot parse route registration line: %s", strings.TrimSpace(line))
		}
		count++
		pattern, expr := match[1], match[2]
		routePatterns[pattern] = true
		if strings.HasPrefix(pattern, "GET /api/v1/me/") || strings.HasPrefix(pattern, "POST /api/v1/me/") {
			continue
		}
		if exempt[pattern] {
			continue
		}
		if strings.Contains(expr, "allowView(") ||
			strings.Contains(expr, "allowAction(") ||
			strings.Contains(expr, "allowActionOrView(") ||
			strings.Contains(expr, "allowAny(") {
			continue
		}
		t.Errorf("route %q has no explicit permission policy", pattern)
	}
	if count < 100 {
		t.Fatalf("parsed only %d API routes; route parsing likely broke", count)
	}

	// Every catalog operation endpoint must be registered by the server.
	registered := map[string]bool{}
	for pattern := range routePatterns {
		method, path, ok := strings.Cut(pattern, " ")
		if !ok {
			t.Fatalf("invalid route pattern %q", pattern)
		}
		registered[method+" "+normalizeRoutePath(path)] = true
	}
	for _, action := range authz.Actions() {
		for _, endpoint := range action.Endpoints {
			method, path, ok := strings.Cut(endpoint, " ")
			if !ok {
				t.Fatalf("action %s has invalid endpoint %q", action.Code, endpoint)
			}
			key := method + " " + normalizeRoutePath(path)
			if !registered[key] {
				t.Errorf("action %s endpoint %q is not registered in server.go", action.Code, endpoint)
			}
		}
	}
}
