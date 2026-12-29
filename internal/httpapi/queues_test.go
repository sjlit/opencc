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
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/confignotify"
	"github.com/sjlit/opencc/internal/configstate"
	queuemodel "github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/queueservice"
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
	def.Revision = 1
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
	if def.Revision > 0 && def.Revision != existing.Revision {
		return configstate.ErrRevisionConflict
	}
	def.Revision = existing.Revision + 1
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
	if expectedVersion > 0 && expectedVersion != def.Revision {
		return configstate.ErrRevisionConflict
	}
	def.Members = members
	def.Revision++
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

func newQueueTestService(store queueservice.Store, users queueservice.UserLookup, notifier confignotify.Notifier) *queueservice.Service {
	return queueservice.New(queueservice.Options{Store: store, Users: users, Config: notifier})
}

func newQueueTestServer(store queueservice.Store, states ...QueueStateProvider) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	controller := &fakeConfigController{}
	deps := Deps{Config: cfg, Logger: logger, Queues: newQueueTestService(store, nil, controller), ConfigController: controller}
	if len(states) > 0 {
		deps.QueueStates = states[0]
	}
	return New(deps)
}

func queueRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = authorizeTestRequest(req, testDomain)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestQueueCRUD(t *testing.T) {
	store := newFakeQueueStore()
	s := newQueueTestServer(store)

	body := `{
		"name":"support",
		"strategy":"round_robin",
		"max_wait_seconds":60,
		"ring_timeout_seconds":20,
		"retry_delay_seconds":5,
		"wrap_up_seconds":10,
		"max_waiting_calls":50,
		"service_level_target_seconds":20,
		"moh":"local_stream://default",
		"tts_engine":"tts_commandline",
		"tts_voice":"zh",
		"announce_template":"您当前排在第{position}位",
		"announce_interval_seconds":30,
		"enabled":true,
		"members":[
			{"user_id":1001,"penalty":0,"enabled":true},
			{"user_id":1002,"penalty":1,"enabled":true}
		]
	}`
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/queues", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"name":"support"`) || !strings.Contains(rec.Body.String(), `"max_wait_seconds":60`) {
		t.Fatalf("unexpected create body %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tts_voice":"zh"`) || !strings.Contains(rec.Body.String(), `"announce_interval_seconds":30`) {
		t.Fatalf("tts fields missing from response: %s", rec.Body.String())
	}
	if len(store.defs["example.com/support"].Members) != 2 {
		t.Fatalf("members not stored: %+v", store.defs["example.com/support"])
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"support"`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/support", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"strategy":"round_robin"`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	update := `{"strategy":"longest_idle_agent","max_wait_seconds":90,"ring_timeout_seconds":25,"enabled":true,"revision":1}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/queues/support", update))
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

	members := `{"members":[{"user_id":1002,"penalty":0,"enabled":true}],"revision":2}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/queues/support/members", members))
	if rec.Code != http.StatusOK {
		t.Fatalf("members status %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.defs["example.com/support"].Members) != 1 {
		t.Fatalf("members not replaced: %+v", store.defs["example.com/support"])
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodDelete, "/api/v1/queues/support", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status %d: %s", rec.Code, rec.Body.String())
	}
	if _, ok := store.defs["example.com/support"]; ok {
		t.Fatal("queue was not deleted")
	}
}

func TestQueueStateAPI(t *testing.T) {
	store := newFakeQueueStore()
	states := &fakeQueueStateProvider{state: acd.QueueState{
		Enabled:            true,
		Strategy:           acd.StrategyRoundRobin,
		WaitingCalls:       2,
		LongestWaitSeconds: 42,
		AssignedAgents:     1,
		Agents: acd.QueueAgentCounts{
			Total: 3, Available: 1, Paused: 1, Busy: 1,
		},
		Stats: acd.QueueStats{Enqueued: 9, Answered: 5, Timeout: 2, Abandoned: 1, Overflow: 1},
	}}
	s := newQueueTestServer(store, states)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/support/state", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("state status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"waiting_calls":2`, `"longest_wait_seconds":42`, `"answered":5`, `"available":1`} {
		if !strings.Contains(body, want) {
			t.Fatalf("state body missing %s: %s", want, body)
		}
	}

	states.err = acd.ErrQueueNotFound
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/missing/state", ""))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "QUEUE_NOT_FOUND") {
		t.Fatalf("unexpected missing state response %d: %s", rec.Code, rec.Body.String())
	}
}

func TestQueueAPIErrors(t *testing.T) {
	store := newFakeQueueStore()
	s := newQueueTestServer(store)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/missing", ""))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "QUEUE_NOT_FOUND") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	store.defs["example.com/support"] = acd.QueueDefinition{Domain: "example.com", Name: "support", Enabled: true}
	body := `{"name":"support","strategy":"longest_idle_agent","enabled":true}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/queues", body))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "QUEUE_EXISTS") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

	body = `{"name":"bad name","strategy":"unknown"}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/queues", body))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_ARGUMENT") {
		t.Fatalf("unexpected response %d: %s", rec.Code, rec.Body.String())
	}

}

func TestQueueStoreErrorRedacted(t *testing.T) {
	queues := newFakeQueueStore()
	queues.err = errors.New("Error 1045: Access denied for user 'opencc'@'localhost'")
	server := newQueueTestServer(queues)

	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, queueRequest(http.MethodGet,
		"/api/v1/queues", ""))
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

func TestQueueUpdateRejectsZeroRevision(t *testing.T) {
	store := newFakeQueueStore()
	s := newQueueTestServer(store)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPost, "/api/v1/queues",
		`{"name":"support","enabled":true,"members":[]}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/queues/support",
		`{"strategy":"longest_idle_agent","enabled":true,"revision":0}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "VERSION_REQUIRED") {
		t.Fatalf("zero revision update status %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/queues/support/members",
		`{"members":[],"revision":0}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "VERSION_REQUIRED") {
		t.Fatalf("zero revision members status %d: %s", rec.Code, rec.Body.String())
	}
}

type fakeQueueWaitingProvider struct {
	waiting []acd.WaitingCall
	err     error
	domain  string
}

func (f *fakeQueueWaitingProvider) WaitingCalls(_ context.Context, domain string) ([]acd.WaitingCall, error) {
	f.domain = domain
	if f.err != nil {
		return nil, f.err
	}
	return f.waiting, nil
}

func TestQueueWaitingRESTFallback(t *testing.T) {
	enqueued := time.Unix(1700000000, 0).UTC()
	provider := &fakeQueueWaitingProvider{waiting: []acd.WaitingCall{
		{
			CallID: "call-1", Node: "fs1", QueueAttemptID: "attempt-1",
			QueueName: "sales", Caller: "13800000001", Callee: "9999",
			Direction: "inbound", EnqueuedAt: enqueued, MaxWait: 120 * time.Second,
		},
		{
			CallID: "call-2", Node: "fs1", QueueAttemptID: "attempt-2",
			QueueName: "support", Caller: "13800000002", Callee: "9998",
			Direction: "inbound", EnqueuedAt: enqueued.Add(time.Second), MaxWait: 300 * time.Second,
		},
	}}
	cfg := config.Default()
	s := New(Deps{
		Config:       cfg,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		QueueWaiting: provider,
	})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/waiting", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("waiting status=%d body=%s", rec.Code, rec.Body.String())
	}
	if provider.domain != testDomain {
		t.Fatalf("domain = %q", provider.domain)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"call_id":"call-1"`, `"queue_name":"sales"`, `"caller":"13800000001"`,
		`"max_wait_seconds":120`, `"enqueued_at":"2023-11-14T22:13:20Z"`,
		`"call_id":"call-2"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("waiting body missing %s: %s", want, body)
		}
	}

	// queue_name filters the fallback list.
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/waiting?queue_name=support", ""))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "call-1") ||
		!strings.Contains(rec.Body.String(), "call-2") {
		t.Fatalf("filtered waiting: %d %s", rec.Code, rec.Body.String())
	}

	// Agents cannot read queue waiting state.
	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/queues/waiting", nil), testDomain, "agent", "1001")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent waiting status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Provider errors map through the queue error writer.
	provider.err = acd.ErrQueueUnavailable
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/waiting", ""))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "QUEUE_UNAVAILABLE") {
		t.Fatalf("unavailable waiting: %d %s", rec.Code, rec.Body.String())
	}

	// Missing provider is explicitly unavailable.
	empty := New(Deps{Config: cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rec = httptest.NewRecorder()
	empty.Handler().ServeHTTP(rec, queueRequest(http.MethodGet, "/api/v1/queues/waiting", ""))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing provider status=%d", rec.Code)
	}
}

func (f *fakeQueueStore) ListQueuesPage(_ context.Context, filter queuemodel.QueueListFilter) ([]acd.QueueDefinition, int64, error) {
	queues, err := f.ListQueues(context.Background(), filter.Domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]acd.QueueDefinition, 0, len(queues))
	for _, def := range queues {
		if filter.Enabled != nil && def.Enabled != *filter.Enabled {
			continue
		}
		if filter.Query != "" && !strings.Contains(strings.ToLower(def.Name), strings.ToLower(filter.Query)) {
			continue
		}
		result = append(result, def)
	}
	items, total := fakePage(result, filter.Limit, filter.Offset)
	return items, total, nil
}

func TestQueueMutationMissingQueuePrecedesMalformedBody(t *testing.T) {
	s := newQueueTestServer(newFakeQueueStore())
	for _, path := range []string{"/api/v1/queues/missing", "/api/v1/queues/missing/members"} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, path, "{"))
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "QUEUE_NOT_FOUND") {
			t.Fatalf("%s status %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	store := newFakeQueueStore()
	store.defs["example.com/support"] = acd.QueueDefinition{Domain: "example.com", Name: "support", Enabled: true}
	s = newQueueTestServer(store)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, queueRequest(http.MethodPut, "/api/v1/queues/support", "{"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_ARGUMENT") {
		t.Fatalf("existing queue malformed body status %d: %s", rec.Code, rec.Body.String())
	}
}
