package ivr

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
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

	flow, err := m.loadFlow(testDomain, "menu", 0)
	if err != nil {
		t.Fatal(err)
	}
	if flow.ID != "menu" || flow.Start().ID != "ask" {
		t.Fatalf("unexpected compiled flow: id %q, start %q", flow.ID, flow.Start().ID)
	}
	// A version of 0 means whatever the provider calls latest; it is cached
	// under 0.
	again, err := m.loadFlow(testDomain, "menu", 0)
	if err != nil || again != flow {
		t.Fatalf("second load did not return the cached flow: %v %v", again, err)
	}
	if got := provider.loadCount(); got != 1 {
		t.Fatalf("provider loads = %d, want 1", got)
	}

	// An explicit version is another entry.
	if _, err := m.loadFlow(testDomain, "menu", 3); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 2 {
		t.Fatalf("provider loads = %d, want 2", got)
	}

	// Invalidating drops every version; flows already running keep theirs.
	m.InvalidateFlow(testDomain, "menu")
	if _, err := m.loadFlow(testDomain, "menu", 0); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != 3 {
		t.Fatalf("provider loads after invalidation = %d, want 3", got)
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
	if flow.Start().ID != DefaultFlow().Start {
		t.Fatalf("built-in flow starts at %q, want %q", flow.Start().ID, DefaultFlow().Start)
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

func TestInvalidateDomainDropsTheFlowsOfThatDomain(t *testing.T) {
	def := decodeDef(t, providerFlow)
	provider := &stubProvider{defs: map[string]*FlowDef{"menu": def, "default": def}}
	m := newStubManager(provider)
	const other = "other.example.com"
	for _, domain := range []string{testDomain, other} {
		for _, id := range []string{"menu", "default"} {
			if _, err := m.loadFlow(domain, id, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := provider.loadCount()

	m.InvalidateDomain(testDomain)
	if _, err := m.loadFlow(testDomain, "menu", 0); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != before+1 {
		t.Fatalf("only the flows of the domain should reload: %d loads, want %d", got, before+1)
	}

	// The default flow is shared from the default domain, so a change there
	// reaches every domain that uses it.
	m.InvalidateDomain(telephony.DefaultDomain)
	if _, err := m.loadFlow(other, "default", 0); err != nil {
		t.Fatal(err)
	}
	if got := provider.loadCount(); got != before+2 {
		t.Fatalf("the default flow should reload in every domain: %d loads, want %d", got, before+2)
	}
}

func TestDefaultFlowCompilesCleanly(t *testing.T) {
	flow, lint := Compile(DefaultFlow())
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

			// The call parks again with the marker still on it, for example
			// when the dialplan parks it after the agent leg ended. The flow
			// gave the call away and must not start over.
			h.repark(flow.ID, flow.Version, nil)
			time.Sleep(150 * time.Millisecond)
			if got := h.results(); got != results {
				t.Fatalf("the flow started again after the handoff: %q, want %q", got, results)
			}
			if actor, ok := h.runningActor(); ok {
				t.Fatalf("an actor runs for a call that was handed off: %v", actor.binding)
			}

			// A park with another marker is a new flow, as usual.
			next := mustCompile(t, `{"id":"next","name":"next","version":2,"start":"n",
			 "nodes":[
			  {"id":"n","runnable":"playback","arguments":{"sound":"spec/n.wav"},
			   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
			  {"id":"bye","runnable":"hangup"}]}`)
			h.install(next)
			h.repark(next.ID, next.Version, nil)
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
