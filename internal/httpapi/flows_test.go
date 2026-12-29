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
	flowmodel "github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/flowservice"
	"github.com/sjlit/opencc/internal/ivr"
)

type fakeFlowStore struct {
	mutex  sync.Mutex
	flows  map[string]map[int]flowmodel.FlowVersion
	active map[string]int
}

func newFakeFlowStore() *fakeFlowStore {
	return &fakeFlowStore{flows: make(map[string]map[int]flowmodel.FlowVersion), active: make(map[string]int)}
}

func flowStoreKey(domain, flowID string) string { return domain + "/" + flowID }

func (f *fakeFlowStore) CreateFlow(_ context.Context, domain string, flow flowmodel.FlowDef) (*flowmodel.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flow.ID)
	if len(f.flows[key]) > 0 {
		return nil, flowmodel.ErrFlowExists
	}
	now := time.Now()
	flow.Version = 1
	item := flowmodel.FlowVersion{
		FlowVersionInfo: flowmodel.FlowVersionInfo{
			Domain: domain, FlowID: flow.ID, Name: flow.Name, Version: 1,
			Active: true, CreatedAt: now, UpdatedAt: now,
		},
		Definition: flow,
	}
	f.flows[key] = map[int]flowmodel.FlowVersion{1: item}
	f.active[key] = 1
	return &item, nil
}

func (f *fakeFlowStore) CreateFlowVersion(_ context.Context, domain, flowID string, flow flowmodel.FlowDef) (*flowmodel.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flowID)
	versions := f.flows[key]
	if len(versions) == 0 {
		return nil, flowmodel.ErrFlowNotFound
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
	item := flowmodel.FlowVersion{
		FlowVersionInfo: flowmodel.FlowVersionInfo{
			Domain: domain, FlowID: flowID, Name: name, Version: flow.Version,
			Active: false, CreatedAt: now, UpdatedAt: now,
		},
		Definition: flow,
	}
	versions[flow.Version] = item
	return &item, nil
}

func (f *fakeFlowStore) LoadFlowVersion(_ context.Context, domain, flowID string, version int) (*flowmodel.FlowVersion, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flowID)
	versions := f.flows[key]
	if len(versions) == 0 {
		return nil, flowmodel.ErrFlowNotFound
	}
	if version == 0 {
		version = f.active[key]
		if version == 0 {
			return nil, flowmodel.ErrFlowNotFound
		}
	}
	item, ok := versions[version]
	if !ok {
		return nil, flowmodel.ErrFlowNotFound
	}
	item.Active = version == f.active[key]
	return &item, nil
}

func (f *fakeFlowStore) ListFlows(_ context.Context, domain string) ([]flowmodel.FlowSummary, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	result := make([]flowmodel.FlowSummary, 0)
	for key, versions := range f.flows {
		if !strings.HasPrefix(key, domain+"/") {
			continue
		}
		latest := maxVersion(versions)
		item := versions[latest]
		result = append(result, flowmodel.FlowSummary{
			FlowID: item.FlowID, Name: item.Name, LatestVersion: item.Version,
			ActiveVersion: f.active[key], UpdatedAt: item.UpdatedAt,
		})
	}
	return result, nil
}

func (f *fakeFlowStore) ListFlowVersions(_ context.Context, domain, flowID string) ([]flowmodel.FlowVersionInfo, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flowID)
	versions := f.flows[key]
	if len(versions) == 0 {
		return nil, flowmodel.ErrFlowNotFound
	}
	result := make([]flowmodel.FlowVersionInfo, 0, len(versions))
	for version, item := range versions {
		info := item.FlowVersionInfo
		info.Active = version == f.active[key]
		result = append(result, info)
	}
	return result, nil
}

func (f *fakeFlowStore) PublishFlowVersion(_ context.Context, domain, flowID string, version int) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flowID)
	if _, ok := f.flows[key][version]; !ok {
		return flowmodel.ErrFlowVersionNotFound
	}
	f.active[key] = version
	return nil
}

func (f *fakeFlowStore) PublishFlowVersionChecked(_ context.Context, domain, flowID string, version int, rollback bool) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	key := flowStoreKey(domain, flowID)
	if _, ok := f.flows[key][version]; !ok {
		return flowmodel.ErrFlowVersionNotFound
	}
	active := f.active[key]
	if rollback {
		if active == 0 || version >= active {
			return flowmodel.ErrFlowVersionActionMismatch
		}
	} else if active > 0 && version < active {
		return flowmodel.ErrFlowVersionActionMismatch
	}
	f.active[key] = version
	return nil
}

func maxVersion(versions map[int]flowmodel.FlowVersion) int {
	max := 0
	for version := range versions {
		if version > max {
			max = version
		}
	}
	return max
}

func newFlowTestService(
	store flowservice.Store,
	queues flowservice.QueueLookup,
	calendars flowservice.CalendarLookup,
	callerLists flowservice.CallerListLookup,
) *flowservice.Service {
	return flowservice.New(flowservice.Options{
		Store:       store,
		Queues:      queues,
		Calendars:   calendars,
		CallerLists: callerLists,
		Language:    ivr.NewFlowLanguage(),
	})
}

func newFlowTestServer(flowStore flowservice.Store) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Flows: newFlowTestService(flowStore, nil, nil, nil)})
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
	s := newFlowTestServer(flowStore)

	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", testFlowBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"version":1`) ||
		!strings.Contains(rec.Body.String(), `"flow_id":"support"`) ||
		!strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("unexpected create body %s", rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/flows", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latest_version":1`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/flows/support", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) {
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
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"version":2`) ||
		!strings.Contains(rec.Body.String(), `"active":false`) {
		t.Fatalf("version status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodGet, "/api/v1/flows/support/versions", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items"`) {
		t.Fatalf("versions status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/publish", `{"version":2}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":2`) ||
		!strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("publish status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/rollback", `{"version":1}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":1`) ||
		!strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("rollback status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/publish", `{"version":9}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("publish missing version status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowAPIStoresVariablesAndExports(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore())
	body := `{
	  "flow_id":"vars",
	  "name":"vars flow",
	  "start":"set",
	  "variables":[{"name":"account","type":"string","default":"guest"}],
	  "exports":[{"variable":"account","name":"cc_var_account"}],
	  "nodes":[
	    {"id":"set","runnable":"assignment","arguments":{"variable":"account","value":"42"},
	     "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
	    {"id":"bye","runnable":"hangup"}
	  ]
	}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"variables"`, `"exports"`, `"cc_var_account"`, `"account"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("create body %s missing %s", rec.Body.String(), want)
		}
	}
	bad := `{
	  "flow_id":"vars-bad","name":"bad export","start":"bye",
	  "exports":[{"variable":"account","name":"cc_call_id"}],
	  "nodes":[{"id":"bye","runnable":"hangup"}]
	}`
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows", bad)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_EXPORT_NAME") {
		t.Fatalf("bad export status %d: %s", rec.Code, rec.Body.String())
	}
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/vars/validate",
		`{"flow_id":"vars","name":"validate vars","start":"bye","variables":[{"name":"x","default":"1"}],"exports":[{"variable":"x","name":"cc_var_x"}],"nodes":[{"id":"bye","runnable":"hangup"}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("validate body status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowAPIRejectsInvalidFlow(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore())
	body := `{"flow_id":"bad","name":"bad","start":"play","nodes":[{"id":"play","runnable":"not-a-node"}]}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FLOW_INVALID") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowAPINotFound(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore())
	rec := flowRequest(t, s, http.MethodGet, "/api/v1/flows/missing", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "FLOW_NOT_FOUND") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowSummaryHelper(t *testing.T) {
	store := newFakeFlowStore()
	if _, err := store.CreateFlow(context.Background(), "example.com", flowmodel.FlowDef{
		ID: "x", Name: "x", Start: "hangup",
		Nodes: []flowmodel.NodeDef{{ID: "hangup", Runnable: "hangup"}},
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
	s := newFlowTestServer(newFakeFlowStore())
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", lintErrorFlowBody)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FLOW_INVALID") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "NO_ERROR_EDGE") {
		t.Fatalf("body %s does not contain lint error code", rec.Body.String())
	}
}

func TestFlowCreateReturnsWarnings(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore())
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
	s := newFlowTestServer(newFakeFlowStore())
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
	s := newFlowTestServer(newFakeFlowStore())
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
	s := newFlowTestServer(flowStore)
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
	s := newFlowTestServer(newFakeFlowStore())
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/other/validate", testFlowBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowValidateAPIMissingQueueNameHasNoSpuriousNotFound(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	flowStore := newFakeFlowStore()
	queues := newFakeQueueStore()
	queueService := newQueueTestService(queues, nil, nil)
	s := New(Deps{
		Config: cfg,
		Logger: logger,
		Flows:  newFlowTestService(flowStore, queueService, nil, nil),
		Queues: queueService,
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
	s := newFlowTestServer(newFakeFlowStore())
	nodes := make([]string, 0, flowmodel.MaxFlowNodes+1)
	for i := 0; i <= flowmodel.MaxFlowNodes; i++ {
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
	flowStore := newFakeFlowStore()
	queues := newFakeQueueStore()
	queueService := newQueueTestService(queues, nil, nil)
	s := New(Deps{
		Config: cfg,
		Logger: logger,
		Flows:  newFlowTestService(flowStore, queueService, nil, nil),
		Queues: queueService,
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

func TestFlowSubflowReferencesAreChecked(t *testing.T) {
	flowStore := newFakeFlowStore()
	if _, err := flowStore.CreateFlow(context.Background(), testDomain, flowmodel.FlowDef{
		ID: "child", Name: "child", Start: "ret",
		Variables: []flowmodel.VariableDef{{Name: "collected"}},
		Nodes:     []flowmodel.NodeDef{{ID: "ret", Runnable: "return"}},
	}); err != nil {
		t.Fatal(err)
	}
	s := newFlowTestServer(flowStore)
	body := `{
	  "flow_id":"parent","name":"parent","start":"sub",
	  "variables":[{"name":"account","default":""}],
	  "nodes":[
	    {"id":"sub","runnable":"subflow","arguments":{
	      "flow_id":"child","version":0,
	      "inputs":{"collected":"${call.caller_number}"},
	      "outputs":{"account":"collected"}},
	     "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
	    {"id":"bye","runnable":"hangup"}
	  ]
	}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid subflow status %d: %s", rec.Code, rec.Body.String())
	}

	selfMissing := `{
	  "flow_id":"selfref","name":"selfref","start":"sub",
	  "nodes":[
	    {"id":"sub","runnable":"subflow","arguments":{"flow_id":"selfref","version":99},
	     "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
	    {"id":"bye","runnable":"hangup"}
	  ]
	}`
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/selfref/validate", selfMissing)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":false`) ||
		!strings.Contains(rec.Body.String(), "SUBFLOW_NOT_FOUND") {
		t.Fatalf("missing explicit self version status %d: %s", rec.Code, rec.Body.String())
	}

	missing := strings.Replace(body, `"flow_id":"child"`, `"flow_id":"missing"`, 1)
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows", missing)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "SUBFLOW_NOT_FOUND") {
		t.Fatalf("missing subflow status %d: %s", rec.Code, rec.Body.String())
	}

	badOutput := strings.Replace(body, `"outputs":{"account":"collected"}`, `"outputs":{"account":"nope"}`, 1)
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/parent2/validate", strings.Replace(badOutput, `"flow_id":"parent"`, `"flow_id":"parent2"`, 1))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":false`) ||
		!strings.Contains(rec.Body.String(), "SUBFLOW_OUTPUT_UNKNOWN") {
		t.Fatalf("bad output status %d: %s", rec.Code, rec.Body.String())
	}

	badInput := strings.Replace(body, `"inputs":{"collected"`, `"inputs":{"unused"`, 1)
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/parent3/validate", strings.Replace(badInput, `"flow_id":"parent"`, `"flow_id":"parent3"`, 1))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) ||
		!strings.Contains(rec.Body.String(), "SUBFLOW_INPUT_UNKNOWN") {
		t.Fatalf("bad input status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowKindsAPI(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore())
	rec := flowRequest(t, s, http.MethodGet, "/api/v1/flow-kinds", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("flow-kinds status %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"kinds"`, `"limits"`, `"playback"`, `"sound"`, `"outcomes"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("flow-kinds body missing %s", want)
		}
	}
}

func TestFlowAPIPersistsLayoutAndValidationLocation(t *testing.T) {
	s := newFlowTestServer(newFakeFlowStore())
	body := `{
	  "flow_id":"layout","name":"layout flow","start":"bye",
	  "nodes":[{"id":"bye","runnable":"hangup"}],
	  "layout":{"nodes":{"bye":{"x":10,"y":20}}}
	}`
	rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"layout"`) ||
		!strings.Contains(rec.Body.String(), `"x":10`) {
		t.Fatalf("layout missing from response: %s", rec.Body.String())
	}
	rec = flowRequest(t, s, http.MethodPost, "/api/v1/flows/layout/validate",
		`{"name":"x","start":"play","nodes":[{"id":"play","runnable":"playback"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("validate status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"field":"sound"`) {
		t.Fatalf("validation issue missing field: %s", rec.Body.String())
	}
}

func (f *fakeFlowStore) ListFlowsPage(_ context.Context, filter flowmodel.FlowListFilter) ([]flowmodel.FlowSummary, int64, error) {
	flows, err := f.ListFlows(context.Background(), filter.Domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]flowmodel.FlowSummary, 0, len(flows))
	for _, flow := range flows {
		if filter.Query != "" {
			q := strings.ToLower(filter.Query)
			if !strings.Contains(strings.ToLower(flow.FlowID), q) && !strings.Contains(strings.ToLower(flow.Name), q) {
				continue
			}
		}
		result = append(result, flow)
	}
	items, total := fakePage(result, filter.Limit, filter.Offset)
	return items, total, nil
}

func (f *fakeFlowStore) ListFlowVersionsPage(_ context.Context, domain, flowID string, limit, offset int) ([]flowmodel.FlowVersionInfo, int64, error) {
	versions, err := f.ListFlowVersions(context.Background(), domain, flowID)
	if err != nil {
		return nil, 0, err
	}
	items, total := fakePage(versions, limit, offset)
	return items, total, nil
}

func TestFlowPublishRollbackDirectionAndPermissions(t *testing.T) {
	flowStore := newFakeFlowStore()
	s := newFlowTestServer(flowStore)

	// v1 active; create v2 and v3, then publish v2 (active=2).
	if rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows", testFlowBody); rec.Code != http.StatusCreated {
		t.Fatalf("create flow status %d: %s", rec.Code, rec.Body.String())
	}
	for _, version := range []string{
		`{"name":"v2","start":"hangup","nodes":[{"id":"hangup","runnable":"hangup"}]}`,
		`{"name":"v3","start":"hangup","nodes":[{"id":"hangup","runnable":"hangup"}]}`,
	} {
		if rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/versions", version); rec.Code != http.StatusCreated {
			t.Fatalf("create version status %d: %s", rec.Code, rec.Body.String())
		}
	}
	if rec := flowRequest(t, s, http.MethodPost, "/api/v1/flows/support/publish", `{"version":2}`); rec.Code != http.StatusOK {
		t.Fatalf("publish v2 status %d: %s", rec.Code, rec.Body.String())
	}

	do := func(method, path, body string, perms map[string]struct{}) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req = authorizeTestRequestWithPermissions(req, testDomain, perms, "custom", "")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	publishOnly := map[string]struct{}{"route.flow.publish": {}}
	rollbackOnly := map[string]struct{}{"route.flow.rollback": {}}

	// Publish endpoint cannot move the active pointer backwards.
	rec := do(http.MethodPost, "/api/v1/flows/support/publish", `{"version":1}`, publishOnly)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "FLOW_VERSION_ACTION_MISMATCH") {
		t.Fatalf("publish older status %d: %s", rec.Code, rec.Body.String())
	}
	// Rollback endpoint requires rollback permission.
	rec = do(http.MethodPost, "/api/v1/flows/support/rollback", `{"version":1}`, publishOnly)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("rollback without permission status %d: %s", rec.Code, rec.Body.String())
	}

	// Rollback endpoint cannot move the active pointer forwards.
	rec = do(http.MethodPost, "/api/v1/flows/support/rollback", `{"version":3}`, rollbackOnly)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "FLOW_VERSION_ACTION_MISMATCH") {
		t.Fatalf("rollback newer status %d: %s", rec.Code, rec.Body.String())
	}
	// Publish endpoint requires publish permission.
	rec = do(http.MethodPost, "/api/v1/flows/support/publish", `{"version":3}`, rollbackOnly)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("publish without permission status %d: %s", rec.Code, rec.Body.String())
	}
	// Rollback to an older version works with rollback permission.
	rec = do(http.MethodPost, "/api/v1/flows/support/rollback", `{"version":1}`, rollbackOnly)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("rollback status %d: %s", rec.Code, rec.Body.String())
	}
	// And publishing a newer version works with publish permission.
	rec = do(http.MethodPost, "/api/v1/flows/support/publish", `{"version":2}`, publishOnly)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("publish newer status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestFlowKindsAPIAvailableWithoutFlowStore(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{
		Config:      cfg,
		Logger:      logger,
		FlowCatalog: ivr.NewFlowLanguage().Catalog,
	})
	rec := flowRequest(t, s, http.MethodGet, "/api/v1/flow-kinds", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"kinds"`) {
		t.Fatalf("flow-kinds without store status %d: %s", rec.Code, rec.Body.String())
	}
}
