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
	"github.com/sjlit/opencc/internal/routing"
)

type fakeTrunkStore struct {
	mutex  sync.Mutex
	trunks map[string]routing.Trunk
}

func newFakeTrunkStore() *fakeTrunkStore {
	return &fakeTrunkStore{trunks: make(map[string]routing.Trunk)}
}

func (f *fakeTrunkStore) ListTrunks(_ context.Context, domain string) ([]routing.Trunk, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	result := make([]routing.Trunk, 0)
	for key, trunk := range f.trunks {
		if strings.HasPrefix(key, domain+"/") {
			result = append(result, trunk)
		}
	}
	return result, nil
}

func (f *fakeTrunkStore) GetTrunk(_ context.Context, domain, name string) (*routing.Trunk, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	trunk, ok := f.trunks[domain+"/"+name]
	if !ok {
		return nil, routing.ErrTrunkNotFound
	}
	return &trunk, nil
}

func (f *fakeTrunkStore) CreateTrunk(_ context.Context, trunk routing.Trunk) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := trunk.Domain + "/" + trunk.Name
	if _, ok := f.trunks[key]; ok {
		return routing.ErrTrunkExists
	}
	trunk.Revision = 1
	trunk.CreatedAt = time.Now()
	trunk.UpdatedAt = trunk.CreatedAt
	f.trunks[key] = trunk
	return nil
}

func (f *fakeTrunkStore) UpdateTrunk(_ context.Context, trunk routing.Trunk) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := trunk.Domain + "/" + trunk.Name
	existing, ok := f.trunks[key]
	if !ok {
		return routing.ErrTrunkNotFound
	}
	if trunk.Revision > 0 && trunk.Revision != existing.Revision {
		return configstate.ErrRevisionConflict
	}
	trunk.Revision = existing.Revision + 1
	trunk.CreatedAt = existing.CreatedAt
	trunk.UpdatedAt = time.Now()
	f.trunks[key] = trunk
	return nil
}

func (f *fakeTrunkStore) DeleteTrunk(_ context.Context, domain, name string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := domain + "/" + name
	if _, ok := f.trunks[key]; !ok {
		return routing.ErrTrunkNotFound
	}
	delete(f.trunks, key)
	return nil
}

type fakeOutboundRouteStore struct {
	mutex  sync.Mutex
	routes map[string]routing.OutboundRoute
}

func newFakeOutboundRouteStore() *fakeOutboundRouteStore {
	return &fakeOutboundRouteStore{routes: make(map[string]routing.OutboundRoute)}
}

func (f *fakeOutboundRouteStore) ListOutboundRoutes(_ context.Context, domain string) ([]routing.OutboundRoute, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	result := make([]routing.OutboundRoute, 0)
	for key, route := range f.routes {
		if strings.HasPrefix(key, domain+"/") {
			result = append(result, route)
		}
	}
	return result, nil
}

func (f *fakeOutboundRouteStore) GetOutboundRoute(_ context.Context, domain, name string) (*routing.OutboundRoute, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	route, ok := f.routes[domain+"/"+name]
	if !ok {
		return nil, routing.ErrOutboundRouteNotFound
	}
	return &route, nil
}

func (f *fakeOutboundRouteStore) CreateOutboundRoute(_ context.Context, route routing.OutboundRoute) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := route.Domain + "/" + route.Name
	if _, ok := f.routes[key]; ok {
		return routing.ErrOutboundRouteExists
	}
	route.Revision = 1
	route.CreatedAt = time.Now()
	route.UpdatedAt = route.CreatedAt
	f.routes[key] = route
	return nil
}

func (f *fakeOutboundRouteStore) UpdateOutboundRoute(_ context.Context, route routing.OutboundRoute) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := route.Domain + "/" + route.Name
	existing, ok := f.routes[key]
	if !ok {
		return routing.ErrOutboundRouteNotFound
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

func (f *fakeOutboundRouteStore) DeleteOutboundRoute(_ context.Context, domain, name string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := domain + "/" + name
	if _, ok := f.routes[key]; !ok {
		return routing.ErrOutboundRouteNotFound
	}
	delete(f.routes, key)
	return nil
}

func newTrunkTestServer(trunks TrunkStore, routes OutboundRouteStore) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Trunks: trunks, OutboundRoutes: routes})
}

func trunkTestRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = authorizeTestRequest(req, testDomainAlt)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestTrunkCRUDAndVersion(t *testing.T) {
	trunks := newFakeTrunkStore()
	s := newTrunkTestServer(trunks, newFakeOutboundRouteStore())

	body := `{
		"name":"peer-a",
		"trunk_mode":"peer",
		"proxy":"192.0.2.10:5060",
		"enabled":true
	}`
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, trunkTestRequest(http.MethodPost, "/api/v1/trunks", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	var created trunkResponse
	if err := decodeAPIData(t, rec, &created); err != nil {
		t.Fatal(err)
	}
	if created.Revision != 1 || created.GatewayName == "" || created.PasswordSet {
		t.Fatalf("unexpected trunk: %+v", created)
	}

	update := `{"name":"peer-a","trunk_mode":"peer","proxy":"192.0.2.11:5060","transport":"udp","enabled":true,"revision":1}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, trunkTestRequest(http.MethodPut, "/api/v1/trunks/peer-a", update))
	if rec.Code != http.StatusOK {
		t.Fatalf("update status %d: %s", rec.Code, rec.Body.String())
	}
	var updated trunkResponse
	if err := decodeAPIData(t, rec, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Proxy != "192.0.2.11:5060" || updated.Revision != 2 {
		t.Fatalf("unexpected updated trunk: %+v", updated)
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, trunkTestRequest(http.MethodPut, "/api/v1/trunks/peer-a", update))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CONFIG_REVISION_CONFLICT") {
		t.Fatalf("expected version conflict, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, trunkTestRequest(http.MethodDelete, "/api/v1/trunks/peer-a", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestOutboundRouteCRUDAndVersion(t *testing.T) {
	trunks := newFakeTrunkStore()
	trunks.trunks["test.local/peer-a"] = routing.Trunk{
		Domain: "test.local", Name: "peer-a", TrunkMode: routing.TrunkModePeer,
		GatewayName: "cc_peer-a", Proxy: "192.0.2.10:5060", Enabled: true, Revision: 1,
	}
	routes := newFakeOutboundRouteStore()
	s := newTrunkTestServer(trunks, routes)

	body := `{
		"name":"nine",
		"priority":10,
		"match_prefix":"9",
		"strip_digits":1,
		"trunk_name":"peer-a",
		"caller_id_mode":"trunk",
		"enabled":true
	}`
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, trunkTestRequest(http.MethodPost, "/api/v1/outbound-routes", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	var created outboundRouteResponse
	if err := decodeAPIData(t, rec, &created); err != nil {
		t.Fatal(err)
	}
	if created.Revision != 1 || created.MatchPrefix != "9" {
		t.Fatalf("unexpected route: %+v", created)
	}

	update := `{"priority":5,"match_prefix":"9","strip_digits":1,"trunk_name":"peer-a","caller_id_mode":"trunk","enabled":true,"revision":1}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, trunkTestRequest(http.MethodPut, "/api/v1/outbound-routes/nine", update))
	if rec.Code != http.StatusOK {
		t.Fatalf("update status %d: %s", rec.Code, rec.Body.String())
	}
	var updated outboundRouteResponse
	if err := decodeAPIData(t, rec, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 2 || updated.Priority != 5 {
		t.Fatalf("unexpected updated route: %+v", updated)
	}
}

func (f *fakeTrunkStore) ListTrunksPage(_ context.Context, filter routing.TrunkListFilter) ([]routing.Trunk, int64, error) {
	trunks, err := f.ListTrunks(context.Background(), filter.Domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]routing.Trunk, 0, len(trunks))
	for _, trunk := range trunks {
		if filter.Enabled != nil && trunk.Enabled != *filter.Enabled {
			continue
		}
		if filter.TrunkMode != "" && string(trunk.TrunkMode) != filter.TrunkMode {
			continue
		}
		if filter.Query != "" && !strings.Contains(strings.ToLower(trunk.Name), strings.ToLower(filter.Query)) {
			continue
		}
		result = append(result, trunk)
	}
	items, total := fakePage(result, filter.Limit, filter.Offset)
	return items, total, nil
}

func (f *fakeOutboundRouteStore) ListOutboundRoutesPage(_ context.Context, filter routing.OutboundRouteListFilter) ([]routing.OutboundRoute, int64, error) {
	routes, err := f.ListOutboundRoutes(context.Background(), filter.Domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]routing.OutboundRoute, 0, len(routes))
	for _, route := range routes {
		if filter.Enabled != nil && route.Enabled != *filter.Enabled {
			continue
		}
		if filter.TrunkName != "" && route.TrunkName != filter.TrunkName {
			continue
		}
		if filter.Query != "" && !strings.Contains(strings.ToLower(route.Name), strings.ToLower(filter.Query)) {
			continue
		}
		result = append(result, route)
	}
	items, total := fakePage(result, filter.Limit, filter.Offset)
	return items, total, nil
}
