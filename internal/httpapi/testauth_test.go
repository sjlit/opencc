package httpapi

import (
	"net/http"

	"github.com/sjlit/opencc/internal/auth"
)

const (
	testDomain    = "example.com"
	testDomainAlt = "ssa.dialme.cn"
)

// authorizeTestRequest injects a Principal so handler tests do not need to
// perform a real login. The auth package has separate end-to-end tests.
func authorizeTestRequest(req *http.Request, domain string) *http.Request {
	return authorizeTestRequestWith(req, domain, "admin", "1001")
}

func authorizeTestRequestWith(req *http.Request, domain, role, extension string) *http.Request {
	return req.WithContext(auth.WithPrincipal(req.Context(), auth.Principal{
		UserID:              1,
		Username:            "tester",
		DisplayName:         "Test User",
		Domain:              domain,
		Role:                role,
		PrimaryDeviceNumber: extension,
		Enabled:             true,
		SessionID:           "test-session",
	}))
}
