package httpapi

import (
	"context"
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

func (f *fakeFlowStore) CreateFlow(_ context.Context, domain string, flow ivr.Flow) (*store.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flow.ID)
	if len(f.flows[key]) > 0 {
		return nil, store.ErrFlowExists
	}
	now := time.Now()
	item := store.FlowVersion{
		FlowVersionInfo: store.FlowVersionInfo{
			Domain: domain, FlowID: flow.ID, Name: flow.Name, Version: 1,
			Enabled: true, CreatedAt: now, UpdatedAt: now,
		},
		Definition: flow,
	}
	item.Definition.Version = 1
	f.flows[key] = map[int]store.FlowVersion{1: item}
	return &item, nil
}

func (f *fakeFlowStore) CreateFlowVersion(_ context.Context, domain, flowID string, flow ivr.Flow) (*store.FlowVersion, error) {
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
		FlowVersionInfo: store.FlowVersionInfo{
			Domain: domain, FlowID: flowID, Name: name, Version: flow.Version,
			Enabled: true, CreatedAt: now, UpdatedAt: now,
		},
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
	cfg.Auth.APIKey = "secret"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Flows: flowStore, FlowCache: cache})
}

func flowRequest(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-API-Key", "secret")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

const testFlowBody = `{
  "flow_id":"support",
  "name":"support ivr",
  "start":"start",
  "nodes":[
    {"id":"start","runable":"start","nexts":[{"result":"@success","target":"hangup"}]},
    {"id":"hangup","runable":"hangup","args":{"cause":"NORMAL_CLEARING"}}
  ]
}`

func TestFlowCRUDAPI(t *testing.T) {
	flowStore := newFakeFlowStore()
	cache := &fakeFlowCache{}
	s := newFlowTestServer(flowStore, cache)

	rec := flowRequest(t, s, http.MethodPost, "/api/v1/domains/example.com/flows", testFlowBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"version":1`) ||
		!strings.Contains(rec.Body.String(), `"flow_id":"support"`) {
		t.Fatalf("unexpected create body %s", rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/domains/example.com/flows", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latest_version":1`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/domains/example.com/flows/support", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	versionBody := `{
	  "name":"support ivr v2",
	  "start":"start",
	  "nodes":[
	    {"id":"start","runable":"start","nexts":[{"result":"@success","target":"hangup"}]},
	    {"id":"hangup","runable":"hangup"}
	  ]
	}`
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/domains/example.com/flows/support/versions", versionBody)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"version":2`) {
		t.Fatalf("version status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/domains/example.com/flows/support/versions", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"versions"`) {
		t.Fatalf("versions status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPut,
		"/api/v1/domains/example.com/flows/support/versions/2/enabled", `{"enabled":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("disable status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPost, "/api/v1/domains/example.com/flows/support/reload", "")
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
	body := `{"flow_id":"bad","name":"bad","nodes":[{"id":"start","runable":"not-a-node"}]}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/domains/example.com/flows", body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FLOW_INVALID") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowAPINotFound(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore(), &fakeFlowCache{})
	rec := flowRequest(t, s, http.MethodGet, "/api/v1/domains/example.com/flows/missing", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "FLOW_NOT_FOUND") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowSummaryHelper(t *testing.T) {
	store := newFakeFlowStore()
	if _, err := store.CreateFlow(context.Background(), "example.com", ivr.Flow{
		ID: "x", Name: "x", Start: "start",
		Nodes: []ivr.Node{{ID: "start", Runable: "start"}},
	}); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListFlows(context.Background(), "example.com")
	if err != nil || len(items) != 1 || items[0].FlowID != "x" {
		t.Fatalf("summary = %+v, err=%v", items, err)
	}
}
