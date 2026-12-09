package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type fakeQueueStore struct {
	defs      map[string]acd.QueueDefinition
	err       error
	lastWrite acd.QueueDefinition
}

func newFakeQueueStore() *fakeQueueStore {
	return &fakeQueueStore{defs: make(map[string]acd.QueueDefinition)}
}

func queueStoreKey(domain, name string) string {
	return domain + "/" + name
}

func (f *fakeQueueStore) LoadQueue(_ context.Context, domain, name string) (*acd.QueueDefinition, error) {
	if f.err != nil {
		return nil, f.err
	}
	def, ok := f.defs[queueStoreKey(domain, name)]
	if !ok {
		return nil, acd.ErrQueueNotFound
	}
	clone := def
	clone.Members = append([]acd.QueueMember(nil), def.Members...)
	return &clone, nil
}

func (f *fakeQueueStore) ListQueues(_ context.Context, domain string) ([]acd.QueueDefinition, error) {
	if f.err != nil {
		return nil, f.err
	}
	result := make([]acd.QueueDefinition, 0)
	for key, def := range f.defs {
		if strings.HasPrefix(key, domain+"/") {
			result = append(result, def)
		}
	}
	return result, nil
}

func (f *fakeQueueStore) CreateQueue(_ context.Context, def acd.QueueDefinition) error {
	if f.err != nil {
		return f.err
	}
	key := queueStoreKey(def.Domain, def.Name)
	if _, ok := f.defs[key]; ok {
		return acd.ErrQueueExists
	}
	def.Version = 1
	f.defs[key] = def
	f.lastWrite = def
	return nil
}

func (f *fakeQueueStore) UpdateQueue(_ context.Context, def acd.QueueDefinition) error {
	if f.err != nil {
		return f.err
	}
	key := queueStoreKey(def.Domain, def.Name)
	existing, ok := f.defs[key]
	if !ok {
		return acd.ErrQueueNotFound
	}
	if def.Version > 0 && def.Version != existing.Version {
		return store.ErrVersionConflict
	}
	def.Version = existing.Version + 1
	f.defs[key] = def
	f.lastWrite = def
	return nil
}

func (f *fakeQueueStore) ReplaceMembers(_ context.Context, domain, name string, members []acd.QueueMember, expectedVersion uint64) error {
	if f.err != nil {
		return f.err
	}
	key := queueStoreKey(domain, name)
	def, ok := f.defs[key]
	if !ok {
		return acd.ErrQueueNotFound
	}
	if expectedVersion > 0 && expectedVersion != def.Version {
		return store.ErrVersionConflict
	}
	def.Members = members
	def.Version++
	f.defs[key] = def
	return nil
}

func (f *fakeQueueStore) DeleteQueue(_ context.Context, domain, name string) error {
	if f.err != nil {
		return f.err
	}
	key := queueStoreKey(domain, name)
	if _, ok := f.defs[key]; !ok {
		return acd.ErrQueueNotFound
	}
	delete(f.defs, key)
	return nil
}

type fakeQueueReloader struct {
	reloads []string
	err     error
}

func (f *fakeQueueReloader) ReloadQueue(_ context.Context, domain, name string) error {
	if f.err != nil {
		return f.err
	}
	f.reloads = append(f.reloads, queueStoreKey(domain, name))
	return nil
}

type fakeQueueStateProvider struct {
	state acd.QueueState
	err   error
}

func (f *fakeQueueStateProvider) QueueState(_ context.Context, domain, name string) (acd.QueueState, error) {
	if f.err != nil {
		return acd.QueueState{}, f.err
	}
	state := f.state
	state.Domain = domain
	state.Name = name
	return state, nil
}

func newQueueTestServer(store QueueStore, reloader QueueReloader, states ...QueueStateProvider) *Server {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps := Deps{Config: cfg, Logger: logger, Queues: store, ACD: reloader}
	if len(states) > 0 {
		deps.QueueStates = states[0]
	}
	return New(deps)
}

func queueRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-API-Key", "secret")
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestQueueCRUD(t *testing.T) {
	store := newFakeQueueStore()
	reloader := &fakeQueueReloader{}
	s := newQueueTestServer(store, reloader)

	body := `{
		"name":"support",
		"strategy":"round-robin",
		"max_wait":60,
		"ring_timeout":20,
		"retry_delay":5,
		"wrap_up":10,
		"max_waiting":50,
		"service_level":20,
		"moh":"local_stream://default",
		"tts_engine":"tts_commandline",
		"tts_voice":"zh",
		"announce_template":"您当前排在第{position}位",
		"announce_interval":30,
		"enabled":true,
		"members":[
			{"extension":"1001","penalty":0,"enabled":true},
			{"extension":"1002","penalty":1,"enabled":true}
		]
	}`
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/domains/example.com/queues", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"name":"support"`) || !strings.Contains(rec.Body.String(), `"max_wait":60`) {
		t.Fatalf("unexpected create body %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tts_voice":"zh"`) || !strings.Contains(rec.Body.String(), `"announce_interval":30`) {
		t.Fatalf("tts fields missing from response: %s", rec.Body.String())
	}
	if len(reloader.reloads) != 1 || reloader.reloads[0] != "example.com/support" {
		t.Fatalf("reloads = %v", reloader.reloads)
	}
	if len(store.defs["example.com/support"].Members) != 2 {
		t.Fatalf("members not stored: %+v", store.defs["example.com/support"])
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/domains/example.com/queues", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"support"`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/domains/example.com/queues/support", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"strategy":"round-robin"`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	update := `{"strategy":"longest-idle-agent","max_wait":90,"ring_timeout":25,"enabled":true,"version":1}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/domains/example.com/queues/support", update))
	if rec.Code != http.StatusOK {
		t.Fatalf("update status %d: %s", rec.Code, rec.Body.String())
	}
	if store.defs["example.com/support"].MaxWait.String() != "1m30s" {
		t.Fatalf("queue was not updated: %+v", store.defs["example.com/support"])
	}
	if len(store.defs["example.com/support"].Members) != 0 {
		t.Fatalf("PUT should replace members: %+v", store.defs["example.com/support"])
	}
	if got := store.defs["example.com/support"]; got.MOH != "local_stream://default" || got.TTSVoice != "" {
		t.Fatalf("PUT should reset omitted fields: %+v", got)
	}

	members := `{"members":[{"extension":"1002","penalty":0,"enabled":true}],"version":2}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/domains/example.com/queues/support/members", members))
	if rec.Code != http.StatusOK {
		t.Fatalf("members status %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.defs["example.com/support"].Members) != 1 {
		t.Fatalf("members not replaced: %+v", store.defs["example.com/support"])
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodDelete, "/api/v1/domains/example.com/queues/support", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status %d: %s", rec.Code, rec.Body.String())
	}
	if _, ok := store.defs["example.com/support"]; ok {
		t.Fatal("queue was not deleted")
	}
}

func TestQueueStateAPI(t *testing.T) {
	store := newFakeQueueStore()
	reloader := &fakeQueueReloader{}
	states := &fakeQueueStateProvider{state: acd.QueueState{
		Enabled:            true,
		Strategy:           acd.StrategyRoundRobin,
		Waiting:            2,
		LongestWaitSeconds: 42,
		Assigned:           1,
		Agents: acd.QueueAgentCounts{
			Total: 3, Available: 1, Paused: 1, Busy: 1,
		},
		Stats: acd.QueueStats{Offered: 9, Answered: 5, Timeout: 2, Abandoned: 1, Overflow: 1},
	}}
	s := newQueueTestServer(store, reloader, states)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/domains/example.com/queues/support/state", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("state status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"waiting":2`, `"longest_wait_seconds":42`, `"answered":5`, `"available":1`} {
		if !strings.Contains(body, want) {
			t.Fatalf("state body missing %s: %s", want, body)
		}
	}

	states.err = acd.ErrQueueNotFound
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/domains/example.com/queues/missing/state", ""))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "QUEUE_NOT_FOUND") {
		t.Fatalf("unexpected missing state response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestQueueAPIErrors(t *testing.T) {
	store := newFakeQueueStore()
	reloader := &fakeQueueReloader{}
	s := newQueueTestServer(store, reloader)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/domains/example.com/queues/missing", ""))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "QUEUE_NOT_FOUND") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	store.defs["example.com/support"] = acd.QueueDefinition{Domain: "example.com", Name: "support", Enabled: true}
	body := `{"name":"support","strategy":"longest-idle-agent","enabled":true}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/domains/example.com/queues", body))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "QUEUE_EXISTS") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	body = `{"name":"bad name","strategy":"unknown"}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/domains/example.com/queues", body))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_ARGUMENT") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	reloader.err = errors.New("reload failed")
	store.defs["example.com/reload"] = acd.QueueDefinition{Domain: "example.com", Name: "reload", Enabled: true}
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodDelete, "/api/v1/domains/example.com/queues/reload", ""))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestQueueStoreErrorRedacted(t *testing.T) {
	queues := newFakeQueueStore()
	queues.err = errors.New("Error 1045: Access denied for user 'opencc'@'localhost'")
	server := newQueueTestServer(queues, &fakeQueueReloader{})

	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, queueRequest(http.MethodGet,
		"/api/v1/domains/ssa.dialme.cn/queues", ""))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if strings.Contains(body, "Access denied") || strings.Contains(body, "1045") {
		t.Fatalf("store error leaked: %s", body)
	}
	if !strings.Contains(body, "queue store error") {
		t.Fatalf("unexpected body: %s", body)
	}
}
