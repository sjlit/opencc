package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store"
)

type fakeFlowCache struct {
	mutex       sync.Mutex
	invalidated []string
}

func (f *fakeFlowCache) InvalidateFlow(domain, flowID string) {
	f.mutex.Lock()
	f.invalidated = append(f.invalidated, domain+"/"+flowID)
	f.mutex.Unlock()
}

type fakeFlowStore struct {
	mutex sync.Mutex
	flows map[string]map[int]store.FlowVersion
}

func newFakeFlowStore() *fakeFlowStore {
	return &fakeFlowStore{flows: make(map[string]map[int]store.FlowVersion)}
}

func flowStoreKey(domain, flowID string) string { return domain + "/" + flowID }

func (f *fakeFlowStore) CreateFlow(_ context.Context, domain string, flow ivr.FlowDef) (*store.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flow.ID)
	if len(f.flows[key]) > 0 {
		return nil, store.ErrFlowExists
	}
	now := time.Now()
	item := store.FlowVersion{
		Domain: domain, FlowID: flow.ID, Name: flow.Name, Version: 1,
		Enabled: true, CreatedAt: now, UpdatedAt: now,
		Definition: flow,
	}
	item.Definition.Version = 1
	f.flows[key] = map[int]store.FlowVersion{1: item}
	return &item, nil
}

func (f *fakeFlowStore) CreateFlowVersion(_ context.Context, domain, flowID string, flow ivr.FlowDef) (*store.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	versions := f.flows[flowStoreKey(domain, flowID)]
	if len(versions) == 0 {
		return nil, ivr.ErrFlowNotFound
	}
	latest := 0
	name := flow.Name
	for version, item := range versions {
		if version > latest {
			latest = version
			if name == "" {
				name = item.Name
			}
		}
	}
	now := time.Now()
	flow.ID = flowID
	flow.Domain = domain
	flow.Name = name
	flow.Version = latest + 1
	item := store.FlowVersion{
		Domain: domain, FlowID: flowID, Name: name, Version: flow.Version,
		Enabled: true, CreatedAt: now, UpdatedAt: now,
		Definition: flow,
	}
	versions[flow.Version] = item
	return &item, nil
}

func (f *fakeFlowStore) LoadFlowVersion(_ context.Context, domain, flowID string, version int) (*store.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	versions := f.flows[flowStoreKey(domain, flowID)]
	if len(versions) == 0 {
		return nil, ivr.ErrFlowNotFound
	}
	if version == 0 {
		for v := len(versions); v > 0; v-- {
			if item, ok := versions[v]; ok && item.Enabled {
				return &item, nil
			}
		}
		return nil, ivr.ErrFlowNotFound
	}
	item, ok := versions[version]
	if !ok {
		return nil, ivr.ErrFlowNotFound
	}
	return &item, nil
}

func (f *fakeFlowStore) ListFlows(_ context.Context, domain string) ([]store.FlowSummary, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	result := make([]store.FlowSummary, 0)
	for key, versions := range f.flows {
		item, ok := f.flows[key][maxVersion(versions)]
		if !ok || !strings.HasPrefix(key, domain+"/") {
			continue
		}
		active := 0
		for version, candidate := range versions {
			if candidate.Enabled && version > active {
				active = version
			}
		}
		result = append(result, store.FlowSummary{
			FlowID: item.FlowID, Name: item.Name, LatestVersion: item.Version,
			ActiveVersion: active, LatestEnabled: item.Enabled, UpdatedAt: item.UpdatedAt,
		})
	}
	return result, nil
}

func (f *fakeFlowStore) ListFlowVersions(_ context.Context, domain, flowID string) ([]store.FlowVersionInfo, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	versions := f.flows[flowStoreKey(domain, flowID)]
	if len(versions) == 0 {
		return nil, ivr.ErrFlowNotFound
	}
	result := make([]store.FlowVersionInfo, 0, len(versions))
	for _, item := range versions {
		result = append(result, item.FlowVersionInfo)
	}
	return result, nil
}

func (f *fakeFlowStore) SetFlowVersionEnabled(_ context.Context, domain, flowID string, version int, enabled bool) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	versions := f.flows[flowStoreKey(domain, flowID)]
	item, ok := versions[version]
	if !ok {
		return store.ErrFlowVersionNotFound
	}
	item.Enabled = enabled
	versions[version] = item
	return nil
}

func maxVersion(versions map[int]store.FlowVersion) int {
	max := 0
	for version := range versions {
		if version > max {
			max = version
		}
	}
	return max
}

func newFlowTestServer(flowStore FlowStore, cache FlowCache) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Flows: flowStore, FlowCache: cache})
}

func flowRequest(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = authorizeTestRequest(req, testDomain)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

const testFlowBody = `{
  "flow_id":"support",
  "name":"support ivr",
  "start":"hangup",
  "nodes":[
    {"id":"hangup","runnable":"hangup","arguments":{"cause":"NORMAL_CLEARING"}}
  ]
}`

func TestFlowCRUDAPI(t *testing.T) {
	flowStore := newFakeFlowStore()
	cache := &fakeFlowCache{}
	s := newFlowTestServer(flowStore, cache)

	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", testFlowBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"version":1`) ||
		!strings.Contains(rec.Body.String(), `"flow_id":"support"`) {
		t.Fatalf("unexpected create body %s", rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/flows", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latest_version":1`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/flows/support", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	versionBody := `{
	  "name":"support ivr v2",
	  "start":"hangup",
	  "nodes":[
	    {"id":"hangup","runnable":"hangup"}
	  ]
	}`
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/versions", versionBody)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"version":2`) {
		t.Fatalf("version status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/flows/support/versions", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"versions"`) {
		t.Fatalf("versions status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPut,
		"/api/v1/flows/support/versions/2/enabled", `{"enabled":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("disable status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/reload", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reloaded"`) {
		t.Fatalf("reload status %d: %s", rec.Code, rec.Body.String())
	}

	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	if len(cache.invalidated) != 4 {
		t.Fatalf("cache invalidations = %v", cache.invalidated)
	}
	for _, item := range cache.invalidated {
		if item != "example.com/support" {
			t.Fatalf("unexpected invalidation %q", item)
		}
	}
}

func TestFlowAPIRejectsInvalidFlow(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	body := `{"flow_id":"bad","name":"bad","start":"play","nodes":[{"id":"play","runnable":"not-a-node"}]}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FLOW_INVALID") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowAPINotFound(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodGet, "/api/v1/flows/missing", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "FLOW_NOT_FOUND") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowSummaryHelper(t *testing.T) {
	store := newFakeFlowStore()
	if _, err := store.CreateFlow(context.Background(), "example.com", ivr.FlowDef{
		ID: "x", Name: "x", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListFlows(context.Background(), "example.com")
	if err != nil || len(items) != 1 || items[0].FlowID != "x" {
		t.Fatalf("summary = %+v, err=%v", items, err)
	}
}

const lintErrorFlowBody = `{
  "flow_id":"lintbad",
  "name":"lint bad",
  "start":"play",
  "nodes":[
    {"id":"play","runnable":"playback","arguments":{"sound":"spec/welcome.wav"},"transitions":[{"result":"@success","next":"hangup"}]},
    {"id":"hangup","runnable":"hangup"}
  ]
}`

func TestFlowCreateRejectsLintError(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", lintErrorFlowBody)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FLOW_INVALID") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "NO_ERROR_EDGE") {
		t.Fatalf("body %s does not contain lint error code", rec.Body.String())
	}
}

func TestFlowCreateReturnsWarnings(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", testFlowBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"warnings"`) ||
		!strings.Contains(rec.Body.String(), "NO_FALLBACK") {
		t.Fatalf("body %s does not contain NO_FALLBACK warning", rec.Body.String())
	}
}

func TestFlowCreateAcceptsFallback(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	body := strings.Replace(lintErrorFlowBody, `"start":"play",`, `"start":"play","fallback":"hangup",`, 1)
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "NO_FALLBACK") {
		t.Fatalf("body %s still contains NO_FALLBACK warning", rec.Body.String())
	}
}

func TestFlowValidateAPIWithBody(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/lintbad/validate", lintErrorFlowBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"valid":false`) || !strings.Contains(body, "NO_ERROR_EDGE") {
		t.Fatalf("unexpected body %s", body)
	}
	if !strings.Contains(body, "NO_FALLBACK") {
		t.Fatalf("body %s does not contain NO_FALLBACK warning", body)
	}
}

func TestFlowValidateAPIStoredVersion(t *testing.T) {
	flowStore := newFakeFlowStore()
	s := newFlowTestServer(flowStore, &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", testFlowBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/validate", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("validate status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"valid":true`) || !strings.Contains(body, "NO_FALLBACK") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestFlowValidateAPIRejectsMismatchedFlowID(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/other/validate", testFlowBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowValidateAPIMissingQueueNameHasNoSpuriousNotFound(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{
		Config:    cfg,
		Logger:    logger,
		Flows:     newFakeFlowStore(),
		FlowCache: &fakeFlowCache{},
		Queues:    newFakeQueueStore(),
	})
	body := `{
	  "flow_id":"q","name":"q","start":"queue",
	  "nodes":[
	    {"id":"queue","runnable":"queue","transitions":[{"result":"@error","next":"hangup"}]},
	    {"id":"hangup","runnable":"hangup"}
	  ]
	}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/q/validate", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if !strings.Contains(out, "MISSING_QUEUE_NAME") {
		t.Fatalf("body %s does not contain MISSING_QUEUE_NAME", out)
	}
	if strings.Contains(out, "QUEUE_NOT_FOUND") {
		t.Fatalf("body %s contains spurious QUEUE_NOT_FOUND", out)
	}
}

func TestFlowValidateAPIReportsTooManyNodesOnce(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	nodes := make([]string, 0, ivr.MaxFlowNodes+1)
	for i := 0; i <= ivr.MaxFlowNodes; i++ {
		nodes = append(nodes, fmt.Sprintf(`{"id":"n%d","runnable":"hangup"}`, i))
	}
	body := fmt.Sprintf(`{"flow_id":"big","name":"big","start":"n0","nodes":[%s]}`,
		strings.Join(nodes, ","))
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/big/validate", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if got := strings.Count(rec.Body.String(), `"TOO_MANY_NODES"`); got != 1 {
		t.Fatalf("TOO_MANY_NODES reported %d times, want 1", got)
	}
}

func TestFlowValidateAPIMalformedQueueNameHasNoSpuriousNotFound(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{
		Config:    cfg,
		Logger:    logger,
		Flows:     newFakeFlowStore(),
		FlowCache: &fakeFlowCache{},
		Queues:    newFakeQueueStore(),
	})
	body := `{
	  "flow_id":"q","name":"q","start":"queue",
	  "nodes":[
	    {"id":"queue","runnable":"queue","arguments":{"queue_name":"support team"},
	     "transitions":[{"result":"@error","next":"hangup"}]},
	    {"id":"hangup","runnable":"hangup"}
	  ]
	}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/q/validate", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if !strings.Contains(out, "INVALID_QUEUE_NAME") {
		t.Fatalf("body %s does not contain INVALID_QUEUE_NAME", out)
	}
	if strings.Contains(out, "QUEUE_NOT_FOUND") {
		t.Fatalf("body %s contains spurious QUEUE_NOT_FOUND", out)
	}
}
