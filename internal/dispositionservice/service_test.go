package dispositionservice

import (
	"context"
	"errors"
	"testing"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	"github.com/sjlit/opencc/internal/disposition"
	"github.com/sjlit/opencc/internal/queue"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

type fakeStore struct {
	codes     []disposition.DispositionCode
	filed     map[string]*cdrquery.CallDisposition
	created   *disposition.DispositionCode
	updated   *disposition.DispositionCode
	deletedID uint64
}

func newFakeStore() *fakeStore {
	return &fakeStore{filed: map[string]*cdrquery.CallDisposition{}}
}

func checkKey(node, callID string) string { return node + "/" + callID }

func (f *fakeStore) ListDispositionCodes(_ context.Context, filter disposition.DispositionCodeFilter) ([]disposition.DispositionCode, error) {
	var result []disposition.DispositionCode
	for _, code := range f.codes {
		if filter.Domain != "" && code.Domain != filter.Domain {
			continue
		}
		if filter.QueueName != "" && code.QueueName != "" && code.QueueName != filter.QueueName {
			continue
		}
		if filter.EnabledOnly && !code.Enabled {
			continue
		}
		result = append(result, code)
	}
	return result, nil
}

func (f *fakeStore) CreateDispositionCode(_ context.Context, code disposition.DispositionCode) (*disposition.DispositionCode, error) {
	code.ID = uint64(len(f.codes) + 1)
	code.Revision = 1
	f.codes = append(f.codes, code)
	f.created = &code
	return &code, nil
}

func (f *fakeStore) UpdateDispositionCode(_ context.Context, code disposition.DispositionCode) error {
	f.updated = &code
	for i := range f.codes {
		if f.codes[i].ID == code.ID {
			f.codes[i] = code
			return nil
		}
	}
	return disposition.ErrCodeNotFound
}

func (f *fakeStore) DeleteDispositionCode(_ context.Context, _ string, id uint64) error {
	f.deletedID = id
	return nil
}

func (f *fakeStore) UpsertCallDisposition(_ context.Context, item cdrquery.CallDisposition) (*cdrquery.CallDisposition, error) {
	filed := item
	f.filed[checkKey(item.Node, item.CallID)] = &filed
	return &filed, nil
}

func (f *fakeStore) GetCallDisposition(_ context.Context, _, node, callID string) (*cdrquery.CallDisposition, error) {
	item, ok := f.filed[checkKey(node, callID)]
	if !ok {
		return nil, disposition.ErrNotFound
	}
	return item, nil
}

type fakeQueues struct {
	defs map[string]queue.QueueDefinition
}

func (f fakeQueues) LoadQueue(_ context.Context, domain, name string) (*queue.QueueDefinition, error) {
	def, ok := f.defs[domain+"/"+name]
	if !ok {
		return nil, queue.ErrQueueNotFound
	}
	return &def, nil
}

type fakeAgents struct {
	view tpregistry.AgentView
	ok   bool
}

func (f *fakeAgents) AgentInfo(string, uint64) (tpregistry.AgentView, bool) {
	return f.view, f.ok
}

type fakeFinisher struct {
	calls int
	err   error
}

func (f *fakeFinisher) AgentFinishWrapUp(context.Context, string, uint64) (tpregistry.AgentView, error) {
	f.calls++
	return tpregistry.AgentView{}, f.err
}

func TestOwnDispositionCodesUsesWrapUpQueue(t *testing.T) {
	store := newFakeStore()
	store.codes = []disposition.DispositionCode{
		{Domain: "example.com", QueueName: "sales", Code: "sold", Enabled: true},
		{Domain: "example.com", QueueName: "support", Code: "other", Enabled: true},
		{Domain: "example.com", Code: "global", Enabled: true},
		{Domain: "example.com", QueueName: "sales", Code: "off", Enabled: false},
	}
	agents := &fakeAgents{view: tpregistry.AgentView{WrapUpQueueName: "sales"}, ok: true}
	service := New(Options{Store: store, Agents: agents})
	codes, err := service.OwnDispositionCodes(context.Background(), "example.com", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 2 || codes[0].Code != "sold" || codes[1].Code != "global" {
		t.Fatalf("codes = %+v", codes)
	}
}

func TestSubmitWrapUpFilesAndFinishes(t *testing.T) {
	store := newFakeStore()
	store.codes = []disposition.DispositionCode{{Domain: "example.com", QueueName: "sales", Code: "sold", Label: "Sold", Enabled: true}}
	queues := fakeQueues{defs: map[string]queue.QueueDefinition{"example.com/sales": {Domain: "example.com", Name: "sales", Enabled: true}}}
	agents := &fakeAgents{
		view: tpregistry.AgentView{
			Domain: "example.com", WrapUpCallID: "call-1", LastCallNode: "fs1",
			WrapUpQueueName: "sales", LastCallID: "call-1",
		},
		ok: true,
	}
	finisher := &fakeFinisher{}
	service := New(Options{Store: store, Queues: queues, Agents: agents, WrapUp: finisher})
	result, agent, err := service.SubmitWrapUp(context.Background(), "Example.COM", 7, " sold ", " note ", true)
	if err != nil {
		t.Fatal(err)
	}
	if result != "wrap_up_finished" || finisher.calls != 1 || agent == nil {
		t.Fatalf("result=%q finisher=%+v agent=%+v", result, finisher, agent)
	}
	filed := store.filed[checkKey("fs1", "call-1")]
	if filed == nil || filed.Code != "sold" || filed.Label != "Sold" || filed.UserID != 7 ||
		filed.QueueName != "sales" || filed.Note != "note" {
		t.Fatalf("filed = %+v", filed)
	}
}

func TestSubmitWrapUpDoesNotFinishWhenRequested(t *testing.T) {
	store := newFakeStore()
	store.codes = []disposition.DispositionCode{{Domain: "example.com", QueueName: "sales", Code: "sold", Enabled: true}}
	agents := &fakeAgents{
		view: tpregistry.AgentView{Domain: "example.com", WrapUpCallID: "call-1", LastCallNode: "fs1", WrapUpQueueName: "sales"},
		ok:   true,
	}
	finisher := &fakeFinisher{}
	service := New(Options{Store: store, Agents: agents, WrapUp: finisher})
	result, _, err := service.SubmitWrapUp(context.Background(), "example.com", 7, "sold", "", false)
	if err != nil || result != "wrap_up_recorded" || finisher.calls != 0 {
		t.Fatalf("result=%q finisher=%d err=%v", result, finisher.calls, err)
	}
}

func TestSubmitWrapUpValidationErrors(t *testing.T) {
	store := newFakeStore()
	store.codes = []disposition.DispositionCode{
		{Domain: "example.com", QueueName: "sales", Code: "callback", RequireNote: true, Enabled: true},
	}
	queues := fakeQueues{defs: map[string]queue.QueueDefinition{
		"example.com/required": {Domain: "example.com", Name: "required", DispositionRequired: true},
	}}
	agents := &fakeAgents{
		view: tpregistry.AgentView{Domain: "example.com", LastCallID: "call-1", LastCallNode: "fs1", LastQueueName: "required"},
		ok:   true,
	}
	service := New(Options{Store: store, Queues: queues, Agents: agents, WrapUp: &fakeFinisher{}})
	cases := []struct {
		queue, code, note string
		want              error
	}{
		{"required", "", "", disposition.ErrDispositionRequired},
		{"sales", "callback", "", disposition.ErrDispositionNoteRequired},
		{"sales", "missing", "", disposition.ErrDispositionCodeInvalid},
	}
	for _, tc := range cases {
		agents.view.LastQueueName = tc.queue
		if tc.queue == "sales" {
			// The code lookup filters queue-specific and global codes. A
			// queue mismatch is simulated by moving the code to sales.
			store.codes[0].QueueName = "sales"
		}
		_, _, err := service.SubmitWrapUp(context.Background(), "example.com", 1, tc.code, tc.note, true)
		if !errors.Is(err, tc.want) {
			t.Fatalf("queue=%s code=%s note=%s error=%v want=%v", tc.queue, tc.code, tc.note, err, tc.want)
		}
	}
	if len(store.filed) != 0 {
		t.Fatalf("invalid input filed a disposition: %+v", store.filed)
	}
}

func TestSubmitWrapUpRequiresControlAndActiveTarget(t *testing.T) {
	if _, _, err := New(Options{Store: newFakeStore()}).SubmitWrapUp(context.Background(), "example.com", 1, "", "", true); !errors.Is(err, disposition.ErrAgentControlUnavailable) {
		t.Fatalf("missing control error = %v", err)
	}
	service := New(Options{Store: newFakeStore(), Agents: &fakeAgents{}, WrapUp: &fakeFinisher{}})
	if _, _, err := service.SubmitWrapUp(context.Background(), "example.com", 1, "", "", true); !errors.Is(err, disposition.ErrAgentNotFound) {
		t.Fatalf("missing agent error = %v", err)
	}
	service = New(Options{Store: newFakeStore(), Agents: &fakeAgents{ok: true}, WrapUp: &fakeFinisher{}})
	if _, _, err := service.SubmitWrapUp(context.Background(), "example.com", 1, "", "", true); !errors.Is(err, disposition.ErrWrapUpNotActive) {
		t.Fatalf("inactive wrap-up error = %v", err)
	}
}

func TestSubmitWrapUpDoneChecksRequiredDisposition(t *testing.T) {
	store := newFakeStore()
	queues := fakeQueues{defs: map[string]queue.QueueDefinition{
		"example.com/required": {Domain: "example.com", Name: "required", DispositionRequired: true},
	}}
	agents := &fakeAgents{
		view: tpregistry.AgentView{
			Domain: "example.com", WrapUpCallID: "call-1", LastCallNode: "fs1",
			WrapUpQueueName: "required", LastCallID: "call-1",
		},
		ok: true,
	}
	finisher := &fakeFinisher{}
	service := New(Options{Store: store, Queues: queues, Agents: agents, WrapUp: finisher})
	if _, _, err := service.SubmitWrapUpDone(context.Background(), "example.com", 1); !errors.Is(err, disposition.ErrDispositionRequired) {
		t.Fatalf("missing disposition error = %v", err)
	}
	if finisher.calls != 0 {
		t.Fatal("wrap-up was finished without required disposition")
	}
	store.filed[checkKey("fs1", "call-1")] = &cdrquery.CallDisposition{Code: "sold"}
	result, _, err := service.SubmitWrapUpDone(context.Background(), "example.com", 1)
	if err != nil || result != "wrap_up_finished" || finisher.calls != 1 {
		t.Fatalf("result=%q calls=%d err=%v", result, finisher.calls, err)
	}
}

func TestSubmitWrapUpIgnoresNotInWrapUpAndRejectsLongNote(t *testing.T) {
	store := newFakeStore()
	agents := &fakeAgents{
		view: tpregistry.AgentView{Domain: "example.com", WrapUpCallID: "call-1", LastCallNode: "fs1"},
		ok:   true,
	}
	finisher := &fakeFinisher{err: tpregistry.ErrAgentNotInWrapUp}
	service := New(Options{Store: store, Agents: agents, WrapUp: finisher})
	if result, _, err := service.SubmitWrapUp(context.Background(), "example.com", 1, "", "", true); err != nil || result != "wrap_up_finished" {
		t.Fatalf("result=%q err=%v", result, err)
	}
	long := make([]byte, 2001)
	for i := range long {
		long[i] = 'a'
	}
	if _, _, err := service.SubmitWrapUp(context.Background(), "example.com", 1, "", string(long), false); !errors.Is(err, disposition.ErrNoteTooLong) {
		t.Fatalf("long note error = %v", err)
	}
}

func TestDispositionCodeDelegation(t *testing.T) {
	store := newFakeStore()
	service := New(Options{Store: store})
	created, err := service.CreateDispositionCode(context.Background(), disposition.DispositionCode{Domain: "example.com", Code: "sold"})
	if err != nil || created.ID != 1 {
		t.Fatalf("created = %+v err=%v", created, err)
	}
	if got, err := service.GetDispositionCode(context.Background(), "example.com", 1); err != nil || got.Code != "sold" {
		t.Fatalf("get = %+v err=%v", got, err)
	}
	if err := service.UpdateDispositionCode(context.Background(), disposition.DispositionCode{ID: 1, Domain: "example.com", Code: "sold2"}); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteDispositionCode(context.Background(), "example.com", 1); err != nil || store.deletedID != 1 {
		t.Fatalf("delete err=%v id=%d", err, store.deletedID)
	}
	if _, err := service.GetDispositionCode(context.Background(), "example.com", 99); !errors.Is(err, disposition.ErrCodeNotFound) {
		t.Fatalf("missing get error = %v", err)
	}
}

func TestSubmitWrapUpWrapsDeviceControlError(t *testing.T) {
	agents := &fakeAgents{
		view: tpregistry.AgentView{Domain: "example.com", WrapUpCallID: "call-1", LastCallNode: "fs1"},
		ok:   true,
	}
	finisher := &fakeFinisher{err: tptypes.ErrDeviceStateChanged}
	service := New(Options{Store: newFakeStore(), Agents: agents, WrapUp: finisher})
	_, _, err := service.SubmitWrapUp(context.Background(), "example.com", 1, "", "", true)
	var controlErr *disposition.DeviceControlError
	if !errors.As(err, &controlErr) || !errors.Is(err, tptypes.ErrDeviceStateChanged) {
		t.Fatalf("error = %v, want DeviceControlError wrapping device state error", err)
	}
}

func TestSubmitWrapUpRequiresDomainAfterControlCheck(t *testing.T) {
	service := New(Options{Store: newFakeStore()})
	if _, _, err := service.SubmitWrapUp(context.Background(), "", 1, "", "", true); !errors.Is(err, disposition.ErrAgentControlUnavailable) {
		t.Fatalf("missing control error = %v, want control unavailable", err)
	}
	service = New(Options{Store: newFakeStore(), Agents: &fakeAgents{}, WrapUp: &fakeFinisher{}})
	if _, _, err := service.SubmitWrapUp(context.Background(), "", 1, "", "", true); !errors.Is(err, disposition.ErrDomainRequired) {
		t.Fatalf("missing domain error = %v", err)
	}
	if _, _, err := service.SubmitWrapUpDone(context.Background(), "", 1); !errors.Is(err, disposition.ErrDomainRequired) {
		t.Fatalf("done missing domain error = %v", err)
	}
}
