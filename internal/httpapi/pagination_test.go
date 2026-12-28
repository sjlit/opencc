package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/ivr"
)

func TestUserListPaginationFiltersAndOptions(t *testing.T) {
	users := newFakeUserStore()
	ctx := context.Background()
	for i, role := range []string{"admin", "agent", "agent"} {
		roleID := uint64(1)
		if role == "agent" {
			roleID = 2
		}
		if err := users.CreateUser(ctx, identity.User{
			Domain: testDomain, Username: []string{"admin1", "agent1", "agent2"}[i],
			DisplayName: "User", RoleID: roleID, RoleCode: role, RoleName: role, Enabled: i != 0, ACDEnabled: role == "agent",
		}); err != nil {
			t.Fatal(err)
		}
	}
	s := newUserTestServer(users)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/users?role_id=2&limit=1&offset=1", nil)
	req = authorizeTestRequest(req, testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items  []userResponse `json:"items"`
		Total  int64          `json:"total"`
		Limit  int            `json:"limit"`
		Offset int            `json:"offset"`
	}
	if err := decodeAPIData(t, rec, &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || page.Limit != 1 || page.Offset != 1 || len(page.Items) != 1 {
		t.Fatalf("unexpected user page: %+v", page)
	}
	if page.Items[0].Role.Code != "agent" {
		t.Fatalf("unexpected role filter result: %+v", page.Items[0])
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/users/options?limit=2", nil)
	req = authorizeTestRequest(req, testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("options status %d: %s", rec.Code, rec.Body.String())
	}
	var options struct {
		Items []userOptionItem `json:"items"`
		Total int64            `json:"total"`
	}
	if err := decodeAPIData(t, rec, &options); err != nil {
		t.Fatal(err)
	}
	if options.Total != 3 || len(options.Items) != 2 || options.Items[0].Value == 0 {
		t.Fatalf("unexpected user options: %+v", options)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/users/options?q=agent2&limit=1&offset=0", nil)
	req = authorizeTestRequest(req, testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered options status %d: %s", rec.Code, rec.Body.String())
	}
	options.Items = nil
	if err := decodeAPIData(t, rec, &options); err != nil {
		t.Fatal(err)
	}
	if options.Total != 1 || len(options.Items) != 1 || options.Items[0].Username != "agent2" {
		t.Fatalf("unexpected filtered user options: %+v", options)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/users/options?limit=1&offset=2", nil)
	req = authorizeTestRequest(req, testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("offset options status %d: %s", rec.Code, rec.Body.String())
	}
	var paged struct {
		Items  []userOptionItem `json:"items"`
		Total  int64            `json:"total"`
		Offset int              `json:"offset"`
	}
	if err := decodeAPIData(t, rec, &paged); err != nil {
		t.Fatal(err)
	}
	if paged.Total != 3 || paged.Offset != 2 || len(paged.Items) != 1 {
		t.Fatalf("unexpected offset options: %+v", paged)
	}
}

func TestFlowRunPagination(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	store := &fakeFlowRunStore{
		runs: []ivr.FlowRun{
			{ID: "run-1", Domain: testDomain, CallID: "c1", FlowID: "support", Status: ivr.RunCompleted, StartedAt: started},
			{ID: "run-2", Domain: testDomain, CallID: "c2", FlowID: "support", Status: ivr.RunCompleted, StartedAt: started},
			{ID: "run-3", Domain: testDomain, CallID: "c3", FlowID: "support", Status: ivr.RunCompleted, StartedAt: started},
		},
	}
	s := newFlowRunTestServer(store)
	rec := flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs?limit=1&offset=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items  []ivr.FlowRun `json:"items"`
		Total  int64         `json:"total"`
		Limit  int           `json:"limit"`
		Offset int           `json:"offset"`
	}
	if err := decodeAPIData(t, rec, &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 3 || page.Limit != 1 || page.Offset != 1 || len(page.Items) != 1 {
		t.Fatalf("unexpected flow run page: %+v", page)
	}
}

func TestEnvelopeErrorHasNullDataAndRequestID(t *testing.T) {
	users := newFakeUserStore()
	s := newUserTestServer(users)
	rec := httptest.NewRecorder()
	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/users/999", nil), testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env["code"] != "USER_NOT_FOUND" || env["message"] == nil || env["data"] != nil || env["request_id"] == "" {
		t.Fatalf("unexpected error envelope: %+v", env)
	}
}
