package httpapi

import (
	"net/http"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/authz"
)

const (
	testDomain    = "example.com"
	testDomainAlt = "test.local"
)

func allTestPermissions() map[string]struct{} {
	set := map[string]struct{}{}
	for _, p := range authz.Pages() {
		set[p.View] = struct{}{}
	}
	for _, a := range authz.Actions() {
		set[a.Code] = struct{}{}
	}
	return set
}

func permissionSetForRole(role string) map[string]struct{} {
	switch role {
	case "admin":
		return allTestPermissions()
	case "supervisor":
		set := map[string]struct{}{}
		add := func(codes ...string) {
			for _, code := range codes {
				set[code] = struct{}{}
			}
		}
		add(
			authz.ViewCode(authz.PageMonitorRealtime), authz.ViewCode(authz.PageMonitorAgent),
			authz.ViewCode(authz.PageMonitorQueue), authz.ViewCode(authz.PageMonitorCall),
			authz.ViewCode(authz.PageMonitorWallboard), authz.ViewCode(authz.PageRecordCdr),
			authz.ViewCode(authz.PageRecordQueueAttempt), authz.ViewCode(authz.PageRecordFlowRun),
			authz.ViewCode(authz.PageReportOperation), authz.ViewCode(authz.PageSettingDevice),
			authz.ViewCode(authz.PageSettingQueue), authz.ViewCode(authz.PageSystemStatus),
			authz.PermMonitorAgentLogin, authz.PermMonitorAgentLogout, authz.PermMonitorAgentPause,
			authz.PermMonitorAgentResume, authz.PermMonitorListen, authz.PermMonitorWhisper,
			authz.PermMonitorBarge, authz.PermMonitorStop, authz.PermMonitorCallOriginate,
			authz.PermMonitorCallAnswer, authz.PermMonitorCallHangup, authz.PermMonitorCallTransfer,
			authz.PermMonitorCallHold, authz.PermMonitorCallUnhold, authz.PermMonitorCallMute,
			authz.PermMonitorCallUnmute, authz.PermRecordCdrRecording, authz.PermSystemStatusNodes,
		)
		return set
	default:
		return map[string]struct{}{}
	}
}

// authorizeTestRequest injects a Principal so handler tests do not need to
// perform a real login. The role argument is a test-only fixture mapped to
// catalog permissions.
func authorizeTestRequest(req *http.Request, domain string) *http.Request {
	return authorizeTestRequestWith(req, domain, "admin", "1001")
}

func authorizeTestRequestWith(req *http.Request, domain, role, extension string) *http.Request {
	return authorizeTestRequestWithPermissions(req, domain, permissionSetForRole(role), role, extension)
}

func testPrincipal(domain, role, extension string) auth.Principal {
	return auth.Principal{
		UserID:              1,
		Username:            "tester",
		DisplayName:         "Test User",
		Domain:              domain,
		RoleID:              testRoleID(role),
		RoleCode:            normalizedTestRole(role),
		RoleName:            normalizedTestRole(role),
		Permissions:         permissionSetForRole(role),
		PrimaryDeviceNumber: extension,
		Enabled:             true,
		SessionID:           "test-session",
	}
}

func testRoleID(role string) uint64 {
	switch role {
	case "admin":
		return 1
	case "supervisor":
		return 2
	case "agent":
		return 3
	default:
		return 4
	}
}

func normalizedTestRole(role string) string {
	switch role {
	case "admin", "supervisor", "agent":
		return role
	default:
		return "tester"
	}
}

func authorizeTestRequestWithPermissions(req *http.Request, domain string, perms map[string]struct{}, role, extension string) *http.Request {
	if perms == nil {
		perms = map[string]struct{}{}
	}
	principal := testPrincipal(domain, role, extension)
	principal.Permissions = perms
	return req.WithContext(auth.WithPrincipal(req.Context(), principal))
}
