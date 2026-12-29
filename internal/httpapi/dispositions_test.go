package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configstate"
	dispositionmodel "github.com/sjlit/opencc/internal/disposition"
	"github.com/sjlit/opencc/internal/dispositionservice"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

// fakeDispositionStore keeps disposition codes and filed call dispositions in
// memory with the same uniqueness rules as the database.
type fakeDispositionStore struct {
	codes  map[uint64]dispositionmodel.DispositionCode
	filed  map[string]cdrquery.CallDisposition
	nextID uint64
}

func newFakeDispositionStore() *fakeDispositionStore {
	return &fakeDispositionStore{codes: map[uint64]dispositionmodel.DispositionCode{}, filed: map[string]cdrquery.CallDisposition{}}
}

func (f *fakeDispositionStore) key(node, callID string) string { return node + "/" + callID }

func (f *fakeDispositionStore) ListDispositionCodes(_ context.Context, filter dispositionmodel.DispositionCodeFilter) ([]dispositionmodel.DispositionCode, error) {
	result := make([]dispositionmodel.DispositionCode, 0, len(f.codes))
	for _, code := range f.codes {
		if code.Domain != filter.Domain {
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

func (f *fakeDispositionStore) CreateDispositionCode(_ context.Context, code dispositionmodel.DispositionCode) (*dispositionmodel.DispositionCode, error) {
	for _, existing := range f.codes {
		if existing.Domain == code.Domain && existing.QueueName == code.QueueName && existing.Code == code.Code {
			return nil, dispositionmodel.ErrCodeExists
		}
	}
	f.nextID++
	code.ID, code.Revision = f.nextID, 1
	f.codes[code.ID] = code
	created := code
	return &created, nil
}

func (f *fakeDispositionStore) UpdateDispositionCode(_ context.Context, code dispositionmodel.DispositionCode) error {
	current, ok := f.codes[code.ID]
	if !ok {
		return dispositionmodel.ErrCodeNotFound
	}
	if current.Revision != code.Revision {
		return configstate.ErrRevisionConflict
	}
	code.Revision = current.Revision + 1
	f.codes[code.ID] = code
	return nil
}

func (f *fakeDispositionStore) DeleteDispositionCode(_ context.Context, _ string, id uint64) error {
	if _, ok := f.codes[id]; !ok {
		return dispositionmodel.ErrCodeNotFound
	}
	delete(f.codes, id)
	return nil
}

func (f *fakeDispositionStore) UpsertCallDisposition(_ context.Context, disposition cdrquery.CallDisposition) (*cdrquery.CallDisposition, error) {
	if disposition.CallID == "" || disposition.UserID == 0 {
		return nil, dispositionmodel.ErrInvalid
	}
	filed := disposition
	f.filed[f.key(disposition.Node, disposition.CallID)] = filed
	return &filed, nil
}

func (f *fakeDispositionStore) GetCallDisposition(_ context.Context, _, node, callID string) (*cdrquery.CallDisposition, error) {
	disposition, ok := f.filed[f.key(node, callID)]
	if !ok {
		return nil, dispositionmodel.ErrNotFound
	}
	return &disposition, nil
}

type wrapUpHarness struct {
	server *Server
	calls  *tpruntime.Manager
	store  *fakeDispositionStore
	device *fakeDeviceService
	queues *fakeQueueStore
}

func newWrapUpHarness(t *testing.T, queue acd.QueueDefinition) *wrapUpHarness {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := &wrapUpHarness{store: newFakeDispositionStore(), device: &fakeDeviceService{}, queues: newFakeQueueStore()}
	h.calls = tpruntime.NewManager(context.Background(), logger, tpruntime.ManagerOptions{DefaultDomain: testDomain})
	t.Cleanup(h.calls.Close)
	queue.Domain = testDomain
	h.queues.defs[queueStoreKey(testDomain, queue.Name)] = queue
	if _, err := h.calls.Devices().AgentLogin(testDomain, 1, "1001"); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"sold", "callback"} {
		if _, err := h.store.CreateDispositionCode(context.Background(), dispositionmodel.DispositionCode{
			Domain: testDomain, QueueName: queue.Name, Code: code, Label: code + "-label",
			RequireNote: code == "callback", Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	queueService := newQueueTestService(h.queues, nil, nil)
	dispositionService := dispositionservice.New(dispositionservice.Options{
		Store: h.store, Queues: queueService, Agents: h.calls.Devices(), WrapUp: h.device,
	})
	h.server = New(Deps{
		Config: config.Default(), Logger: logger, Calls: h.calls,
		DeviceControl: h.device, Queues: queueService, Dispositions: dispositionService,
	})
	return h
}

// connectedCall gives the agent a finished connected call, optionally in a
// wrap-up that has already expired.
func (h *wrapUpHarness) connectedCall(t *testing.T, callID, queue string, wrapUp time.Duration) {
	t.Helper()
	key := tptypes.CallKey{Node: "fs1", ID: callID}
	if _, err := h.calls.Devices().TryAcquireForACD(testDomain, 1, tpregistry.AcquireRequest{
		CallKey: key, QueueName: queue, WrapUp: wrapUp, Caller: "13800138000",
		EnqueuedAt: time.Now().Add(-12 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	h.calls.Devices().MarkConnected(testDomain, 1, key)
	h.calls.ReleaseDeviceCall(key)
}

func (h *wrapUpHarness) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = authorizeTestRequestWith(req, testDomain, "agent", "1001")
	rec := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(rec, req)
	return rec
}

func wrapUpQueue(required bool) acd.QueueDefinition {
	return acd.QueueDefinition{Name: "sales", Enabled: true, DispositionRequired: required}
}

func TestOwnWrapUpFilesDispositionAndFinishesWrapUp(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	h.connectedCall(t, "call-wrap-1", "sales", time.Minute)

	rec := h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"sold","note":"客户满意"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"wrap_up_finished"`) {
		t.Fatalf("wrap-up status=%d body=%s", rec.Code, rec.Body.String())
	}
	filed, err := h.store.GetCallDisposition(context.Background(), testDomain, "fs1", "call-wrap-1")
	if err != nil || filed.Code != "sold" || filed.Label != "sold-label" || filed.Note != "客户满意" || filed.UserID != 1 {
		t.Fatalf("filed disposition = %+v, err=%v", filed, err)
	}
	if len(h.device.actions) != 1 || h.device.actions[0] != "finish_wrap_up" {
		t.Fatalf("device actions = %v, want finish_wrap_up", h.device.actions)
	}
}

func TestOwnWrapUpCanBeRecordedWithoutFinishing(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	h.connectedCall(t, "call-wrap-2", "sales", time.Minute)

	rec := h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"sold","finish":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"wrap_up_recorded"`) {
		t.Fatalf("wrap-up status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(h.device.actions) != 0 {
		t.Fatalf("wrap-up must stay active when finish=false, actions=%v", h.device.actions)
	}
	if view, _ := h.calls.Devices().AgentInfo(testDomain, 1); view.ACDState != tpregistry.AcdStateWrapUp || view.WrapUpCallID != "call-wrap-2" {
		t.Fatalf("agent view after recording = %+v", view)
	}
}

func TestOwnWrapUpStillFilesAfterTimerExpired(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	h.connectedCall(t, "call-wrap-3", "sales", time.Nanosecond)
	if view, _ := h.calls.Devices().AgentInfo(testDomain, 1); view.ACDState != tpregistry.AcdStateAvailable || view.LastCallID != "call-wrap-3" {
		t.Fatalf("agent view = %+v, want available with last call", view)
	}

	// The wrap-up already ended: the disposition is filed and finishing the
	// (absent) wrap-up is an idempotent no-op rather than an error.
	h.device.err = tpregistry.ErrAgentNotInWrapUp
	rec := h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"sold"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"wrap_up_finished"`) {
		t.Fatalf("late wrap-up status=%d body=%s", rec.Code, rec.Body.String())
	}
	if filed, err := h.store.GetCallDisposition(context.Background(), testDomain, "fs1", "call-wrap-3"); err != nil || filed.Code != "sold" {
		t.Fatalf("late disposition = %+v, err=%v", filed, err)
	}
}

func TestOwnWrapUpEnforcesQueueRequirements(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(true))
	h.connectedCall(t, "call-wrap-4", "sales", time.Minute)

	rec := h.post(t, "/api/v1/me/agent/wrap-up/done", `{}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "DISPOSITION_REQUIRED") {
		t.Fatalf("done without disposition status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"unknown"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "DISPOSITION_CODE_INVALID") {
		t.Fatalf("unknown code status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"callback"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "DISPOSITION_NOTE_REQUIRED") {
		t.Fatalf("missing note status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(h.device.actions) != 0 {
		t.Fatalf("rejected submissions must not finish wrap-up, actions=%v", h.device.actions)
	}

	// Once the required code is filed, the wrap-up can be finished separately.
	rec = h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"callback","note":"周二回访","finish":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("file with note status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.post(t, "/api/v1/me/agent/wrap-up/done", `{}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":"wrap_up_finished"`) {
		t.Fatalf("done after disposition status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestOwnWrapUpWithoutRecentCall(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	rec := h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"sold"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "WRAPUP_NOT_ACTIVE") {
		t.Fatalf("wrap-up without call status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestOwnDispositionCodesListEnabledQueueCodes(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	if _, err := h.store.CreateDispositionCode(context.Background(), dispositionmodel.DispositionCode{
		Domain: testDomain, Code: "other", Label: "other", Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/me/disposition-codes?queue_name=sales", nil), testDomain, "agent", "1001")
	rec := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "other") || !strings.Contains(body, `"total":2`) {
		t.Fatalf("own codes status=%d body=%s", rec.Code, body)
	}

	// Without queue_name the queue of the latest call decides, so a code that
	// only belongs to another queue is not offered.
	if _, err := h.store.CreateDispositionCode(context.Background(), dispositionmodel.DispositionCode{
		Domain: testDomain, QueueName: "support", Code: "ticket", Label: "ticket", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	h.connectedCall(t, "call-codes-1", "sales", time.Minute)
	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/me/disposition-codes", nil), testDomain, "agent", "1001")
	rec = httptest.NewRecorder()
	h.server.Handler().ServeHTTP(rec, req)
	body = rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "ticket") || !strings.Contains(body, `"total":2`) {
		t.Fatalf("own codes for implicit queue status=%d body=%s", rec.Code, body)
	}
}

func TestOwnHangupScopeSelectsLegOrCall(t *testing.T) {
	svc := &fakeDeviceService{}
	s := newExtensionTestServer(svc)
	post := func(path string) {
		req := authorizeTestRequestWith(httptest.NewRequest(http.MethodPost, path, nil), testDomain, "agent", "2002")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	post("/api/v1/me/device/hangup")
	post("/api/v1/me/device/hangup?scope=call&cause=NORMAL_CLEARING")
	post("/api/v1/me/device/hangup?scope=leg&cause=CALL_REJECTED")
	if actions := svc.actions; len(actions) != 3 || actions[0] != "hangup" || actions[1] != "hangup" || actions[2] != "hangup_leg" {
		t.Fatalf("actions = %v, want two call hangups then a leg hangup", actions)
	}

	req := authorizeTestRequestWith(httptest.NewRequest(http.MethodPost, "/api/v1/me/device/hangup?scope=device", nil), testDomain, "agent", "2002")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_ARGUMENT") {
		t.Fatalf("invalid scope status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDispositionCodeCRUDRequiresPermissionAndRevision(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	do := func(role, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = authorizeTestRequestWith(req, testDomain, role, "1001")
		rec := httptest.NewRecorder()
		h.server.Handler().ServeHTTP(rec, req)
		return rec
	}

	if rec := do("agent", http.MethodPost, "/api/v1/disposition-codes", `{"code":"won","label":"赢单"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent create status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec := do("admin", http.MethodPost, "/api/v1/disposition-codes", `{"code":"won","label":"赢单","queue_name":"sales"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var id uint64
	for _, code := range h.store.codes {
		if code.Code == "won" {
			id = code.ID
		}
	}
	rec = do("admin", http.MethodPut, fmt.Sprintf("/api/v1/disposition-codes/%d", id), `{"code":"won","label":"成交"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "VERSION_REQUIRED") {
		t.Fatalf("update without revision status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do("admin", http.MethodPut, fmt.Sprintf("/api/v1/disposition-codes/%d", id), `{"code":"won","label":"成交","revision":1}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revision":2`) {
		t.Fatalf("update status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do("admin", http.MethodDelete, fmt.Sprintf("/api/v1/disposition-codes/%d", id), ``)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = do("admin", http.MethodDelete, fmt.Sprintf("/api/v1/disposition-codes/%d", id), ``)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestOwnWrapUpPreservesDeviceControlErrorMapping(t *testing.T) {
	h := newWrapUpHarness(t, wrapUpQueue(false))
	h.connectedCall(t, "call-wrap-control-error", "sales", time.Minute)
	h.device.err = tptypes.ErrDeviceStateChanged

	rec := h.post(t, "/api/v1/me/agent/wrap-up", `{"code":"sold"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "DEVICE_STATE_CHANGED") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
