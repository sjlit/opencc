package ivr

import (
	"context"
	"errors"
	"fmt"
	flowmodel "github.com/sjlit/opencc/internal/flow"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubProvider serves flow definitions to the manager.
type stubProvider struct {
	mutex sync.Mutex
	defs  map[string]*FlowDef // flow id -> definition
	err   error               // returned instead of a definition
	loads []string            // "<domain>/<flow id>/<version>" per load
}

func (p *stubProvider) LoadFlow(_ context.Context, domain, flowID string, version int) (*FlowDef, error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.loads = append(p.loads, fmt.Sprintf("%s/%s/%d", domain, flowID, version))
	if p.err != nil {
		return nil, p.err
	}
	def, ok := p.defs[flowID]
	if !ok {
		return nil, ErrFlowNotFound
	}
	return def, nil
}

func (p *stubProvider) loadCount() int {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return len(p.loads)
}

func newStubManager(provider *stubProvider) *Manager {
	return NewManager(context.Background(), nil, nil, testManagerLogger(),
		WithDefaultDomain(testDomain), WithFlowProvider(provider))
}

const providerFlow = `{
 "id":"menu","name":"menu","version":3,"start":"ask",
 "nodes":[
  {"id":"ask","runnable":"input","arguments":{"sound":"spec/menu.wav"},
   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},
    {"result":"@invalid","next":"bye"},{"result":"@error","next":"bye"}]},
  {"id":"bye","runnable":"hangup"}]}`

func TestManagerCompilesAndCachesAFlow(t *testing.T) {
	provider := &stubProvider{defs: map[string]*FlowDef{"menu": decodeDef(t, providerFlow)}}
	m := newStubManager(provider)

	// Version 0 asks the provider for the active revision; the definition
	// carries the concrete version (3) and is cached under it.
	flow, err := m.loadFlow(testDomain, "menu", 0)
	if err != nil {
		t.Fatal(err)
	}
	if flow.ID != "menu" || flow.Start().ID != "ask" || flow.Version != 3 {
		t.Fatalf("unexpected compiled flow: id %q, start %q, version %d", flow.ID, flow.Start().ID, flow.Version)
	}
	// A concrete version hits the immutable cache without asking the provider.
	again, err := m.loadFlow(testDomain, "menu", 3)
	if err != nil || again != flow {
		t.Fatalf("concrete load did not return the cached flow: %v %v", again, err)
	}
	if got := provider.loadCount(); got != 1 {
		t.Fatalf("provider loads = %d, want 1", got)
	}

	// An explicit version that was not cached is another immutable entry.
	if _, err := m.loadFlow(testDomain, "menu", 4); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 2 {
		t.Fatalf("provider loads = %d, want 2", got)
	}
	// Loading 4 again is cached.
	if _, err := m.loadFlow(testDomain, "menu", 4); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 2 {
		t.Fatalf("provider loads = %d, want 2", got)
	}
}

func TestManagerRejectsAFlowThatDoesNotCompile(t *testing.T) {
	// An edge points at a node that does not exist.
	provider := &stubProvider{defs: map[string]*FlowDef{
		"menu": decodeDef(t, strings.Replace(providerFlow, `"next":"bye"`, `"next":"gone"`, 1)),
	}}
	m := newStubManager(provider)

	for range 2 {
		flow, err := m.loadFlow(testDomain, "menu", 0)
		if err == nil || flow != nil {
			t.Fatalf("an invalid flow was loaded: %v, %v", flow, err)
		}
		var invalid *ValidationError
		if !errors.As(err, &invalid) {
			t.Fatalf("error %v does not carry the validation issues", err)
		}
	}
	// A rejected flow is never cached, so fixing it takes effect at once.
	if got := provider.loadCount(); got != 2 {
		t.Fatalf("provider loads = %d, want 2", got)
	}
}

func TestManagerServesTheBuiltInFlowWhenTheDefaultCannotBeLoaded(t *testing.T) {
	provider := &stubProvider{err: errors.New("database is down")}
	m := newStubManager(provider)

	flow, err := m.loadFlow(testDomain, "default", 0)
	if err != nil || flow == nil {
		t.Fatalf("no built-in flow for the default: %v, %v", flow, err)
	}
	if flow.Start().ID != flowmodel.DefaultFlow().Start {
		t.Fatalf("built-in flow starts at %q, want %q", flow.Start().ID, flowmodel.DefaultFlow().Start)
	}
	// It is not cached: the provider is asked again, so the stored flow
	// takes over as soon as the database is back.
	if _, err := m.loadFlow(testDomain, "default", 0); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 2 {
		t.Fatalf("provider loads = %d, want 2", got)
	}

	// Only the default flow has a built-in substitute.
	if flow, err := m.loadFlow(testDomain, "menu", 0); err == nil || flow != nil {
		t.Fatalf("a named flow was invented: %v, %v", flow, err)
	}
}

func TestCachedVersionsAreIndependent(t *testing.T) {
	defaultDef := decodeDef(t, providerFlow)
	defaultDef.ID = "default"
	provider := &stubProvider{defs: map[string]*FlowDef{
		"menu":    decodeDef(t, providerFlow),
		"default": defaultDef,
	}}
	m := newStubManager(provider)
	for _, id := range []string{"menu", "default"} {
		if _, err := m.loadFlow(testDomain, id, 3); err != nil {
			t.Fatal(err)
		}
	}
	before := provider.loadCount()
	// Every concrete version is immutable; reading it again never hits the
	// provider again, even for another domain's shared default lookup.
	for _, id := range []string{"menu", "default"} {
		if _, err := m.loadFlow(testDomain, id, 3); err != nil {
			t.Fatal(err)
		}
	}
	if got := provider.loadCount(); got != before {
		t.Fatalf("cached reads called provider: %d loads, want %d", got, before)
	}
}

func TestDefaultFlowCompilesCleanly(t *testing.T) {
	flow, lint := Compile(flowmodel.DefaultFlow())
	if flow == nil {
		t.Fatalf("built-in flow does not compile: %v", lint.Errors)
	}
	if len(lint.Warnings) != 0 {
		t.Fatalf("built-in flow has warnings: %v", lint.Warnings)
	}
}

// repark parks the flow leg again with the given flow marker.
func (h *flowHarness) repark(flowID string, version int, fields map[string]string) {
	park := h.event("CHANNEL_PARK")
	park.Set("variable_cc_flow_id", flowID)
	park.Set("variable_cc_flow_version", fmt.Sprint(version))
	for name, value := range fields {
		park.Set(name, value)
	}
	h.calls.HandleEvent(park)
}

// runningActor is the flow actor of the test call, if one runs.
func (h *flowHarness) runningActor() (*Actor, bool) {
	h.flow.mutex.Lock()
	defer h.flow.mutex.Unlock()
	actor := h.flow.actors[testKey()]
	return actor, actor != nil
}

func TestHandoffPreventsARestartOnRepark(t *testing.T) {
	const dialplanFlow = `{
	 "id":"dial","name":"dial","version":1,"start":"a",
	 "nodes":[
	  {"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
	   "transitions":[{"result":"@success","next":"x"},{"result":"@timeout","next":"x"},{"result":"@error","next":"x"}]},
	  {"id":"x","runnable":"transfer","arguments":{"target":"9999","transfer_mode":"dialplan"},
	   "transitions":[{"result":"@no_answer","next":"bye"},{"result":"@busy","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	cases := []struct {
		name     string
		flow     string
		handOver func(h *flowHarness)
	}{
		{"queue connected", queueFlow, func(h *flowHarness) {
			h.queue.awaitEnqueued(h.t)
			h.queue.finish(nil)
		}},
		{"dialplan transfer", dialplanFlow, func(h *flowHarness) {
			h.awaitApp("playback spec/a.wav")
			h.playbackDone()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFlowHarness(t)
			flow := mustCompile(t, tc.flow)
			h.call(flow)
			tc.handOver(h)
			h.awaitIdle()
			results := h.results()
			if results == "" || strings.HasSuffix(results, "@hangup") {
				t.Fatalf("the flow did not hand the call off: %q", results)
			}

			// In production the channel still carries the run id written by
			// the manager. A repeated park for the same binding must not
			// restart the flow even when that variable is present.
			runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
			if err != nil || len(runs) == 0 {
				t.Fatalf("runs = %+v, err=%v", runs, err)
			}
			runID := runs[0].ID
			h.repark(flow.ID, flow.Version, map[string]string{"variable_cc_flow_run_id": runID})
			time.Sleep(150 * time.Millisecond)
			if got := h.results(); got != results {
				t.Fatalf("the flow started again after the handoff: %q, want %q", got, results)
			}
			if actor, ok := h.runningActor(); ok {
				t.Fatalf("an actor runs for a call that was handed off: %v", actor.binding)
			}

			// A park with another marker is a new flow even though the
			// channel still carries the previous terminal run id.
			next := mustCompile(t, `{"id":"next","name":"next","version":2,"start":"n",
			 "nodes":[
			  {"id":"n","runnable":"playback","arguments":{"sound":"spec/n.wav"},
			   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
			  {"id":"bye","runnable":"hangup"}]}`)
			h.install(next)
			h.repark(next.ID, next.Version, map[string]string{"variable_cc_flow_run_id": runID})
			h.awaitApp("playback spec/n.wav")
		})
	}
}

func TestManagerStartsTheFlowWithTheCallAttributes(t *testing.T) {
	h := newFlowHarness(t)
	flow := mustCompile(t, `{"id":"t","name":"t","version":1,"start":"x",
	 "nodes":[
	  {"id":"x","runnable":"assignment","arguments":{"variable":"where","value":"${call.destination}"},
	   "transitions":[{"result":"@success","next":"hand"},{"result":"@error","next":"bye"}]},
	  {"id":"hand","runnable":"transfer","arguments":{"target":"${where}","transfer_mode":"dialplan"},
	   "transitions":[{"result":"@no_answer","next":"bye"},{"result":"@busy","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	h.install(flow)
	h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
	h.repark(flow.ID, flow.Version, map[string]string{
		"Caller-Destination-Number": "9999",
		"Caller-Caller-Id-Name":     "OpenCC",
	})
	assertResults(t, h, "x:@success hand:@success")
	if !slices.Contains(h.apiCommands(), "uuid_transfer "+testLeg+" 9999 XML default") {
		t.Fatalf("the parked destination did not reach the flow: %q", h.apiCommands())
	}
}

func TestManagerHangsUpACallWhoseFlowCannotRun(t *testing.T) {
	cases := []struct {
		name     string
		provider *stubProvider
		flowID   string
	}{
		{"no such flow", nil, "missing"},
		{"stored flow does not compile", &stubProvider{defs: map[string]*FlowDef{
			"broken": decodeDef(t, `{"id":"broken","name":"broken","version":1,"start":"gone","nodes":[
			 {"id":"a","runnable":"hangup"}]}`),
		}}, "broken"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if tc.provider != nil {
				opts = append(opts, WithFlowProvider(tc.provider))
			}
			h := newFlowHarness(t, opts...)
			h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
			h.repark(tc.flowID, 1, nil)
			// The caller is not left parked on a flow that cannot run.
			h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
			h.awaitIdle()
		})
	}
}

func TestManagerIgnoresAParkWithoutAFlowMarker(t *testing.T) {
	h := newFlowHarness(t)
	h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
	h.repark("", 0, nil)
	time.Sleep(100 * time.Millisecond)
	if apis := h.apiCommands(); len(apis) != 0 {
		t.Fatalf("a park without a flow marker reached FreeSWITCH: %q", apis)
	}
	if actor, ok := h.runningActor(); ok {
		t.Fatalf("a flow started without a marker: %v", actor.flow.ID)
	}
}

func TestForceCloseCallOnlyEndsACallWithALiveFlowLeg(t *testing.T) {
	h := newFlowHarness(t)
	h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
	waitFor(t, time.Second, func() bool {
		_, ok := h.calls.Get(testKey())
		return ok
	})

	// Another leg's id leaves the call alone.
	h.flow.forceCloseCall(testKey(), "other-leg", forceCloseReason)
	time.Sleep(100 * time.Millisecond)
	if _, ended := h.endInfo(); ended {
		t.Fatal("a call was closed for a leg that is not the flow leg")
	}

	h.flow.forceCloseCall(testKey(), testLeg, forceCloseReason)
	waitFor(t, time.Second, func() bool {
		info, _ := h.endInfo()
		return info.EndReason == forceCloseReason
	})

	// A second request changes nothing.
	h.flow.forceCloseCall(testKey(), testLeg, "later")
	if info, _ := h.endInfo(); info.EndReason != forceCloseReason {
		t.Fatalf("end reason changed to %q", info.EndReason)
	}
}

type stubResolver struct {
	mutex  sync.Mutex
	active map[string]int
}

func (r *stubResolver) ResolveFlowActive(_ context.Context, _ string, flowID string) (int, bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	version, ok := r.active[flowID]
	return version, ok
}

func (r *stubResolver) set(flowID string, version int) {
	r.mutex.Lock()
	r.active[flowID] = version
	r.mutex.Unlock()
}

func TestManagerWithoutResolverLoadsActiveVersionFromProvider(t *testing.T) {
	provider := &stubProvider{defs: map[string]*FlowDef{"menu": decodeDef(t, providerFlow)}}
	m := newStubManager(provider)
	for range 2 {
		flow, err := m.loadFlow(testDomain, "menu", 0)
		if err != nil || flow.Version != 3 {
			t.Fatalf("flow=%+v err=%v", flow, err)
		}
	}
	if got := provider.loadCount(); got != 2 {
		t.Fatalf("provider loads = %d, want 2 (no active-version cache without resolver)", got)
	}
}

func TestManagerFollowsActiveFlowResolverImmediately(t *testing.T) {
	provider := &stubProvider{defs: map[string]*FlowDef{"menu": decodeDef(t, providerFlow)}}
	resolver := &stubResolver{active: map[string]int{"menu": 3}}
	m := NewManager(context.Background(), nil, nil, testManagerLogger(),
		WithDefaultDomain(testDomain), WithFlowProvider(provider), WithActiveFlowResolver(resolver))
	flow, err := m.loadFlow(testDomain, "menu", 0)
	if err != nil || flow.Version != 3 {
		t.Fatalf("flow=%+v err=%v", flow, err)
	}
	resolver.set("menu", 4)
	flow, err = m.loadFlow(testDomain, "menu", 0)
	if err != nil || flow.Version != 4 {
		t.Fatalf("published flow=%+v err=%v", flow, err)
	}
	provider.mutex.Lock()
	loads := slices.Clone(provider.loads)
	provider.mutex.Unlock()
	if len(loads) != 2 || loads[0] != testDomain+"/menu/3" || loads[1] != testDomain+"/menu/4" {
		t.Fatalf("loads = %q", loads)
	}
}

func TestManagerFlowCacheIsBounded(t *testing.T) {
	provider := &stubProvider{defs: map[string]*FlowDef{"menu": decodeDef(t, providerFlow)}}
	m := NewManager(context.Background(), nil, nil, testManagerLogger(),
		WithDefaultDomain(testDomain), WithFlowProvider(provider), WithFlowCacheSize(2))
	for _, version := range []int{1, 2, 3} {
		if _, err := m.loadFlow(testDomain, "menu", version); err != nil {
			t.Fatal(err)
		}
	}
	if got := provider.loadCount(); got != 3 {
		t.Fatalf("provider loads = %d, want 3", got)
	}
	// versions 1 and 2 were evicted; loading 1 asks the provider again.
	if _, err := m.loadFlow(testDomain, "menu", 1); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 4 {
		t.Fatalf("provider loads after eviction = %d, want 4", got)
	}
	// version 3 is still cached.
	if _, err := m.loadFlow(testDomain, "menu", 3); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 4 {
		t.Fatalf("provider loads for cached version = %d, want 4", got)
	}
}
