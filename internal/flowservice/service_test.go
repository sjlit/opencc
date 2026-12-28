package flowservice

import (
	"context"
	"errors"
	"strings"
	"testing"

	calendarmodel "github.com/sjlit/opencc/internal/calendar"
	callermodel "github.com/sjlit/opencc/internal/callerlist"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/queue"
)

type fakeStore struct {
	createdFlow       *flow.FlowDef
	createdVersion    *flow.FlowDef
	createdDomain     string
	createdVersionID  string
	publishedVersion  int
	publishedRollback bool
	publishErr        error
	loadVersion       int
	loadFlow          *flow.FlowVersion
	loadErr           error
	createFlowErr     error
	createVersionErr  error
	listFilter        flow.FlowListFilter
	versionFilter     struct {
		domain, flowID string
		limit, offset  int
	}
	versionList []flow.FlowVersionInfo
	summaryList []flow.FlowSummary
}

func (f *fakeStore) ListFlowsPage(_ context.Context, filter flow.FlowListFilter) ([]flow.FlowSummary, int64, error) {
	f.listFilter = filter
	return f.summaryList, int64(len(f.summaryList)), nil
}

func (f *fakeStore) ListFlowVersionsPage(_ context.Context, domain, flowID string, limit, offset int) ([]flow.FlowVersionInfo, int64, error) {
	f.versionFilter.domain = domain
	f.versionFilter.flowID = flowID
	f.versionFilter.limit = limit
	f.versionFilter.offset = offset
	return f.versionList, int64(len(f.versionList)), nil
}

func (f *fakeStore) LoadFlowVersion(_ context.Context, _, _ string, version int) (*flow.FlowVersion, error) {
	f.loadVersion = version
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	if f.loadFlow != nil {
		return f.loadFlow, nil
	}
	return &flow.FlowVersion{}, nil
}

func (f *fakeStore) CreateFlow(_ context.Context, domain string, def flow.FlowDef) (*flow.FlowVersion, error) {
	if f.createFlowErr != nil {
		return nil, f.createFlowErr
	}
	f.createdDomain = domain
	f.createdFlow = &def
	return &flow.FlowVersion{
		FlowVersionInfo: flow.FlowVersionInfo{Domain: domain, FlowID: def.ID, Name: def.Name, Version: 1, Active: true},
		Definition:      def,
	}, nil
}

func (f *fakeStore) CreateFlowVersion(_ context.Context, domain, flowID string, def flow.FlowDef) (*flow.FlowVersion, error) {
	if f.createVersionErr != nil {
		return nil, f.createVersionErr
	}
	f.createdVersion = &def
	f.createdVersionID = flowID
	return &flow.FlowVersion{
		FlowVersionInfo: flow.FlowVersionInfo{Domain: domain, FlowID: flowID, Name: def.Name, Version: 2},
		Definition:      def,
	}, nil
}

func (f *fakeStore) PublishFlowVersionChecked(_ context.Context, _, _ string, version int, rollback bool) error {
	if f.publishErr != nil {
		return f.publishErr
	}
	f.publishedVersion = version
	f.publishedRollback = rollback
	return nil
}

type fakeLanguage struct {
	lint        flow.LintResult
	expression  map[string][]string
	variables   map[string]map[string]bool
	catalog     flow.KindCatalog
	compileSeen *flow.FlowDef
}

func (f *fakeLanguage) Compile(def *flow.FlowDef) flow.LintResult {
	f.compileSeen = def
	return f.lint
}

func (f *fakeLanguage) FlowVariables(def *flow.FlowDef) map[string]bool {
	if vars := f.variables[def.ID]; vars != nil {
		return vars
	}
	result := map[string]bool{}
	for _, v := range def.Variables {
		result[v.Name] = true
	}
	return result
}

func (f *fakeLanguage) ExpressionListRefs(text string) []string {
	return f.expression[text]
}

func (f *fakeLanguage) Catalog() flow.KindCatalog { return f.catalog }

type fakeQueueLookup struct{ err error }

func (f fakeQueueLookup) LoadQueue(context.Context, string, string) (*queue.QueueDefinition, error) {
	return &queue.QueueDefinition{}, f.err
}

type fakeCalendarLookup struct{ err error }

func (f fakeCalendarLookup) GetCalendar(context.Context, string, string) (*calendarmodel.Calendar, error) {
	return &calendarmodel.Calendar{}, f.err
}

type fakeCallerListLookup struct{ err error }

func (f fakeCallerListLookup) GetCallerList(context.Context, string, string) (*callermodel.CallerList, error) {
	return &callermodel.CallerList{}, f.err
}

type fakeNotifier struct {
	notifies  int
	waits     int
	waitCtxOK bool
}

func (f *fakeNotifier) Notify() { f.notifies++ }

func (f *fakeNotifier) NotifyAndWaitRouting(ctx context.Context) {
	f.waits++
	f.waitCtxOK = ctx.Err() == nil
}

type notifyOnly struct{ notifies int }

func (f *notifyOnly) Notify() { f.notifies++ }

func testDefinition() flow.FlowDef {
	return flow.FlowDef{
		ID: "support", Name: " support ", Start: "hangup",
		Nodes: []flow.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}
}

func TestCreateFlowValidatesNormalizesAndNotifies(t *testing.T) {
	store := &fakeStore{}
	notifier := &fakeNotifier{}
	language := &fakeLanguage{}
	service := New(Options{Store: store, Language: language, Config: notifier})
	item, lint, err := service.CreateFlow(context.Background(), "Example.COM", "support", testDefinition())
	if err != nil {
		t.Fatal(err)
	}
	if item.FlowID != "support" || item.Name != "support" || !item.Active {
		t.Fatalf("item = %+v", item)
	}
	if store.createdFlow == nil || store.createdFlow.ID != "support" ||
		store.createdFlow.Domain != "Example.COM" || store.createdFlow.Name != "support" {
		t.Fatalf("stored definition = %+v", store.createdFlow)
	}
	if language.compileSeen == nil || language.compileSeen.ID != "support" {
		t.Fatal("compile did not receive the prepared definition")
	}
	if notifier.waits != 1 || !notifier.waitCtxOK {
		t.Fatalf("notifier calls = %+v", notifier)
	}
	if lint.Errors != nil {
		t.Fatalf("lint = %+v", lint)
	}
}

func TestCreateFlowFallsBackToNotifyOnly(t *testing.T) {
	store := &fakeStore{}
	notifier := &notifyOnly{}
	service := New(Options{Store: store, Language: &fakeLanguage{}, Config: notifier})
	if _, _, err := service.CreateFlow(context.Background(), "example.com", "support", testDefinition()); err != nil {
		t.Fatal(err)
	}
	if notifier.notifies != 1 {
		t.Fatalf("notifies = %d, want 1", notifier.notifies)
	}
}

func TestCreateFlowRejectsInvalidInputBeforeStore(t *testing.T) {
	store := &fakeStore{}
	service := New(Options{Store: store, Language: &fakeLanguage{}})
	cases := []struct {
		name     string
		flowID   string
		def      flow.FlowDef
		wantText string
	}{
		{"bad id", "Bad ID", testDefinition(), "invalid flow_id"},
		{"missing name", "support", flow.FlowDef{Start: "hangup", Nodes: []flow.NodeDef{{ID: "hangup", Runnable: "hangup"}}}, "name is required"},
		{"long name", "support", flow.FlowDef{Name: strings.Repeat("a", 129), Start: "hangup", Nodes: []flow.NodeDef{{ID: "hangup", Runnable: "hangup"}}}, "name is too long"},
		{"no nodes", "support", flow.FlowDef{Name: "x", Start: "hangup"}, "nodes are required"},
		{"too many nodes", "support", flow.FlowDef{Name: "x", Nodes: make([]flow.NodeDef, flow.MaxFlowNodes+1)}, "too many nodes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := service.CreateFlow(context.Background(), "example.com", tc.flowID, tc.def); !errors.Is(err, flow.ErrFlowInvalid) ||
				!strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %v, want ErrFlowInvalid containing %q", err, tc.wantText)
			}
		})
	}
	if store.createdFlow != nil {
		t.Fatal("store was called for invalid input")
	}
}

func TestCreateFlowWrapsCompileErrors(t *testing.T) {
	language := &fakeLanguage{lint: flow.LintResult{Errors: []flow.Issue{{Code: "NO_ERROR_EDGE", Message: "missing"}}}}
	service := New(Options{Store: &fakeStore{}, Language: language})
	_, lint, err := service.CreateFlow(context.Background(), "example.com", "support", testDefinition())
	if !errors.Is(err, flow.ErrFlowInvalid) || !strings.Contains(err.Error(), "NO_ERROR_EDGE") {
		t.Fatalf("error = %v", err)
	}
	if len(lint.Errors) != 1 {
		t.Fatalf("lint = %+v", lint)
	}
}

func TestCreateFlowVersionDoesNotNotify(t *testing.T) {
	store := &fakeStore{}
	notifier := &fakeNotifier{}
	service := New(Options{Store: store, Language: &fakeLanguage{}, Config: notifier})
	def := testDefinition()
	def.Name = ""
	item, _, err := service.CreateFlowVersion(context.Background(), "example.com", "support", def)
	if err != nil {
		t.Fatal(err)
	}
	if item.Version != 2 || store.createdVersionID != "support" {
		t.Fatalf("item = %+v", item)
	}
	if notifier.notifies != 0 || notifier.waits != 0 {
		t.Fatalf("version creation notified config: %+v", notifier)
	}
}

func TestValidateDefinitionChecksStoreReferences(t *testing.T) {
	store := &fakeStore{
		loadErr: flow.ErrFlowVersionNotFound,
	}
	language := &fakeLanguage{
		expression: map[string][]string{"in_list( vip )": {"vip", "vip"}},
	}
	service := New(Options{
		Store:       store,
		Queues:      fakeQueueLookup{err: queue.ErrQueueNotFound},
		Calendars:   fakeCalendarLookup{err: calendarmodel.ErrCalendarNotFound},
		CallerLists: fakeCallerListLookup{err: callermodel.ErrCallerListNotFound},
		Language:    language,
	})
	def := flow.FlowDef{
		ID: "support", Name: "support", Start: "q",
		Nodes: []flow.NodeDef{
			{ID: "q", Runnable: "queue", Arguments: []byte(`{"queue_name":"sales"}`)},
			{ID: "s", Runnable: "schedule", Arguments: []byte(`{"calendar":"work"}`)},
			{ID: "e", Runnable: "expression", Arguments: []byte(`{"expression":"in_list( vip )"}`)},
			{ID: "sub", Runnable: "subflow", Arguments: []byte(`{"flow_id":"child","version":3,"outputs":{"x":"missing"}}`)},
		},
	}
	lint, err := service.ValidateDefinition(context.Background(), "example.com", "support", def)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"QUEUE_NOT_FOUND", "CALENDAR_NOT_FOUND", "CALLER_LIST_NOT_FOUND", "SUBFLOW_NOT_FOUND"} {
		found := false
		for _, issue := range lint.Errors {
			if issue.Code == code {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing %s in %+v", code, lint.Errors)
		}
	}
	if len(lint.Errors) != 4 {
		t.Fatalf("duplicate expression refs produced extra errors: %+v", lint.Errors)
	}
}

func TestValidateDefinitionSubflowContract(t *testing.T) {
	child := &flow.FlowVersion{
		FlowVersionInfo: flow.FlowVersionInfo{Domain: "example.com", FlowID: "child", Version: 2},
		Definition: flow.FlowDef{
			ID: "child", Variables: []flow.VariableDef{{Name: "collected"}},
		},
	}
	store := &fakeStore{loadFlow: child}
	language := &fakeLanguage{}
	service := New(Options{Store: store, Language: language})
	def := flow.FlowDef{
		ID: "parent", Name: "parent", Start: "sub",
		Nodes: []flow.NodeDef{{
			ID: "sub", Runnable: "subflow",
			Arguments: []byte(`{"flow_id":"child","version":2,"inputs":{"collected":"${call.caller}"},"outputs":{"account":"missing"}}`),
		}},
	}
	lint, err := service.ValidateDefinition(context.Background(), "example.com", "parent", def)
	if err != nil {
		t.Fatal(err)
	}
	if len(lint.Errors) != 1 || lint.Errors[0].Code != "SUBFLOW_OUTPUT_UNKNOWN" {
		t.Fatalf("errors = %+v", lint.Errors)
	}
}

func TestValidateDefinitionAppendsNameTooLong(t *testing.T) {
	service := New(Options{Store: &fakeStore{}, Language: &fakeLanguage{}})
	def := testDefinition()
	def.Name = strings.Repeat("a", 129)
	lint, err := service.ValidateDefinition(context.Background(), "example.com", "support", def)
	if err != nil {
		t.Fatal(err)
	}
	if len(lint.Errors) != 1 || lint.Errors[0].Code != "NAME_TOO_LONG" {
		t.Fatalf("lint = %+v", lint)
	}
	if lint.Warnings == nil || lint.Errors == nil {
		t.Fatalf("issue slices must be non-nil: %+v", lint)
	}
}

func TestValidateVersionLoadsStoredDefinition(t *testing.T) {
	store := &fakeStore{loadFlow: &flow.FlowVersion{Definition: testDefinition()}}
	service := New(Options{Store: store, Language: &fakeLanguage{}})
	if _, err := service.ValidateVersion(context.Background(), "example.com", "support", 4); err != nil {
		t.Fatal(err)
	}
	if store.loadVersion != 4 {
		t.Fatalf("load version = %d, want 4", store.loadVersion)
	}
}

func TestPublishForwardsRollbackAndNotifies(t *testing.T) {
	store := &fakeStore{}
	notifier := &fakeNotifier{}
	service := New(Options{Store: store, Language: &fakeLanguage{}, Config: notifier})
	item, err := service.Publish(context.Background(), "example.com", "support", 3, true)
	if err != nil {
		t.Fatal(err)
	}
	if item == nil || store.publishedVersion != 3 || !store.publishedRollback {
		t.Fatalf("publish = %+v store=%+v", item, store)
	}
	if notifier.waits != 1 {
		t.Fatalf("notifier = %+v", notifier)
	}
}

func TestPublishErrorsDoNotNotify(t *testing.T) {
	store := &fakeStore{publishErr: flow.ErrFlowVersionActionMismatch}
	notifier := &fakeNotifier{}
	service := New(Options{Store: store, Language: &fakeLanguage{}, Config: notifier})
	if _, err := service.Publish(context.Background(), "example.com", "support", 3, false); !errors.Is(err, flow.ErrFlowVersionActionMismatch) {
		t.Fatalf("error = %v", err)
	}
	if notifier.notifies != 0 {
		t.Fatalf("notify count = %d", notifier.notifies)
	}
}

func TestCatalogAndListDelegation(t *testing.T) {
	catalog := flow.KindCatalog{Limits: flow.CatalogLimits{MaxNodes: flow.MaxFlowNodes}}
	store := &fakeStore{
		summaryList: []flow.FlowSummary{{FlowID: "support"}},
		versionList: []flow.FlowVersionInfo{{FlowID: "support", Version: 1}},
	}
	service := New(Options{Store: store, Language: &fakeLanguage{catalog: catalog}})
	if got := service.Catalog(); got.Limits.MaxNodes != flow.MaxFlowNodes {
		t.Fatalf("catalog = %+v", got)
	}
	items, total, err := service.ListFlowsPage(context.Background(), flow.FlowListFilter{Domain: "example.com"})
	if err != nil || total != 1 || len(items) != 1 || store.listFilter.Domain != "example.com" {
		t.Fatalf("list = %+v %d %v filter=%+v", items, total, err, store.listFilter)
	}
	versions, total, err := service.ListFlowVersionsPage(context.Background(), "example.com", "support", 10, 20)
	if err != nil || total != 1 || len(versions) != 1 || store.versionFilter.limit != 10 || store.versionFilter.offset != 20 {
		t.Fatalf("versions = %+v %d %v filter=%+v", versions, total, err, store.versionFilter)
	}
}
