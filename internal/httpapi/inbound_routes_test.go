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
	"github.com/sjlit/opencc/internal/configstate"
	flowmodel "github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/routing"
)

type fakeInboundRouteStore struct {
	mutex  sync.Mutex
	routes map[string]routing.InboundRoute
}

func newFakeInboundRouteStore() *fakeInboundRouteStore {
	return &fakeInboundRouteStore{routes: make(map[string]routing.InboundRoute)}
}

func inboundRouteKey(domain, destination string) string { return domain + "/" + destination }

func (f *fakeInboundRouteStore) ListInboundRoutes(_ context.Context, domain string) ([]routing.InboundRoute, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	result := make([]routing.InboundRoute, 0)
	for _, route := range f.routes {
		if route.Domain == domain {
			result = append(result, route)
		}
	}
	return result, nil
}

func (f *fakeInboundRouteStore) GetInboundRoute(_ context.Context, domain, destination string) (*routing.InboundRoute, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	route, ok := f.routes[inboundRouteKey(domain, destination)]
	if !ok {
		return nil, routing.ErrInboundRouteNotFound
	}
	return &route, nil
}

func (f *fakeInboundRouteStore) CreateInboundRoute(_ context.Context, route routing.InboundRoute) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := inboundRouteKey(route.Domain, route.Destination)
	if _, ok := f.routes[key]; ok {
		return routing.ErrInboundRouteExists
	}
	now := time.Now()
	route.Revision = 1
	route.CreatedAt = now
	route.UpdatedAt = now
	f.routes[key] = route
	return nil
}

func (f *fakeInboundRouteStore) UpdateInboundRoute(_ context.Context, route routing.InboundRoute) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := inboundRouteKey(route.Domain, route.Destination)
	existing, ok := f.routes[key]
	if !ok {
		return routing.ErrInboundRouteNotFound
	}
	if route.Revision > 0 && route.Revision != existing.Revision {
		return configstate.ErrRevisionConflict
	}
	route.Revision = existing.Revision + 1
	route.CreatedAt = existing.CreatedAt
	route.UpdatedAt = time.Now()
	f.routes[key] = route
	return nil
}

func (f *fakeInboundRouteStore) DeleteInboundRoute(_ context.Context, domain, destination string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := inboundRouteKey(domain, destination)
	if _, ok := f.routes[key]; !ok {
		return routing.ErrInboundRouteNotFound
	}
	delete(f.routes, key)
	return nil
}

func newInboundRouteTestServer(routes InboundRouteStore) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, InboundRoutes: routes})
}

func inboundRouteRequest(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = authorizeTestRequest(req, testDomain)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestInboundRouteCRUDAPI(t *testing.T) {
	routes := newFakeInboundRouteStore()
	s := newInboundRouteTestServer(routes)

	rec := inboundRouteRequest(t, s, http.MethodPost, "/api/v1/inbound-routes",
		`{"destination":"9999","flow_id":"default","flow_version":0}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"destination":"9999"`) {
		t.Fatalf("unexpected create body %s", rec.Body.String())
	}

	rec = inboundRouteRequest(t, s, http.MethodGet, "/api/v1/inbound-routes", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items"`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = inboundRouteRequest(t, s, http.MethodGet, "/api/v1/inbound-routes/9999", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"flow_id":"default"`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	rec = inboundRouteRequest(t, s, http.MethodPut, "/api/v1/inbound-routes/9999",
		`{"flow_id":"support","flow_version":2,"enabled":false,"revision":1}`)
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"flow_id":"support"`) ||
		!strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("update status %d: %s", rec.Code, rec.Body.String())
	}

	rec = inboundRouteRequest(t, s, http.MethodDelete, "/api/v1/inbound-routes/9999", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status %d: %s", rec.Code, rec.Body.String())
	}
	rec = inboundRouteRequest(t, s, http.MethodGet, "/api/v1/inbound-routes/9999", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "INBOUND_ROUTE_NOT_FOUND") {
		t.Fatalf("deleted get status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestInboundRouteAPIRejectsInvalidInput(t *testing.T) {
	s := newInboundRouteTestServer(newFakeInboundRouteStore())
	cases := []string{
		`{"destination":"bad destination","flow_id":"default"}`,
		`{"destination":"9999","flow_id":"Bad ID"}`,
		`{"destination":"9999","flow_id":"default","flow_version":-1}`,
	}
	for _, body := range cases {
		rec := inboundRouteRequest(t, s, http.MethodPost, "/api/v1/inbound-routes", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s -> status %d: %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestInboundRouteRejectsForeignDefaultFlow(t *testing.T) {
	routes := newFakeInboundRouteStore()
	flowsStore := newFakeFlowStore()
	if _, err := flowsStore.CreateFlow(context.Background(), "default", flowmodel.FlowDef{
		ID: "default", Name: "shared default", Start: "hangup",
		Nodes: []flowmodel.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger, InboundRoutes: routes, Flows: newFlowTestService(flowsStore, nil, nil, nil)})

	rec := inboundRouteRequest(t, s, http.MethodPost, "/api/v1/inbound-routes",
		`{"destination":"9999","flow_id":"default","flow_version":0}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "flow default version 0 not found") {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := flowsStore.CreateFlow(context.Background(), testDomain, flowmodel.FlowDef{
		ID: "default", Name: "domain default", Start: "hangup",
		Nodes: []flowmodel.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}); err != nil {
		t.Fatal(err)
	}
	rec = inboundRouteRequest(t, s, http.MethodPost, "/api/v1/inbound-routes",
		`{"destination":"9999","flow_id":"default","flow_version":0}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("per-domain default create status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestInboundRouteAPIUnavailable(t *testing.T) {
	s := newInboundRouteTestServer(nil)
	rec := inboundRouteRequest(t, s, http.MethodGet, "/api/v1/inbound-routes", "")
	if rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), "INBOUND_ROUTE_STORE_UNAVAILABLE") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func (f *fakeInboundRouteStore) ListInboundRoutesPage(_ context.Context, filter routing.InboundRouteListFilter) ([]routing.InboundRoute, int64, error) {
	routes, err := f.ListInboundRoutes(context.Background(), filter.Domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]routing.InboundRoute, 0, len(routes))
	for _, route := range routes {
		if filter.Enabled != nil && route.Enabled != *filter.Enabled {
			continue
		}
		if filter.FlowID != "" && route.FlowID != filter.FlowID {
			continue
		}
		if filter.Query != "" {
			q := strings.ToLower(filter.Query)
			if !strings.Contains(strings.ToLower(route.Destination), q) && !strings.Contains(strings.ToLower(route.FlowID), q) {
				continue
			}
		}
		result = append(result, route)
	}
	items, total := fakePage(result, filter.Limit, filter.Offset)
	return items, total, nil
}
