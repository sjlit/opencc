package app

import (
	"reflect"
	"testing"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/telephony"
)

type recordingCallSink struct {
	updated []string
	closed  []string
}

func (r *recordingCallSink) CallUpdated(info telephony.CallInfo) {
	r.updated = append(r.updated, info.CallID)
}

func (r *recordingCallSink) CallClosed(info telephony.CallInfo) {
	r.closed = append(r.closed, info.CallID)
}

type recordingStateSink struct {
	events []string
}

func (r *recordingStateSink) ApplyState(domain, eventType string, changes []schema.StateChange) {
	r.events = append(r.events, domain+":"+eventType)
}

func TestCallSinkFanoutFiltersNilAndPreservesOrder(t *testing.T) {
	first := &recordingCallSink{}
	second := &recordingCallSink{}
	fanout := newCallSinkFanout(nil, first, nil, second)
	fanout.CallUpdated(telephony.CallInfo{CallID: "c1"})
	fanout.CallClosed(telephony.CallInfo{CallID: "c2"})
	if !reflect.DeepEqual(first.updated, []string{"c1"}) || !reflect.DeepEqual(second.updated, []string{"c1"}) {
		t.Fatalf("updated first=%v second=%v", first.updated, second.updated)
	}
	if !reflect.DeepEqual(first.closed, []string{"c2"}) || !reflect.DeepEqual(second.closed, []string{"c2"}) {
		t.Fatalf("closed first=%v second=%v", first.closed, second.closed)
	}

	var nilFanout *callSinkFanout
	nilFanout.CallUpdated(telephony.CallInfo{})
	nilFanout.CallClosed(telephony.CallInfo{})
	(&callSinkFanout{}).CallUpdated(telephony.CallInfo{})
}

func TestStateSinkFanoutFiltersNilAndPreservesOrder(t *testing.T) {
	first := &recordingStateSink{}
	second := &recordingStateSink{}
	sink := newStateSinkFanout(nil, first, nil, second)
	sink.ApplyState("test.local", "calls", nil)
	if !reflect.DeepEqual(first.events, []string{"test.local:calls"}) ||
		!reflect.DeepEqual(second.events, []string{"test.local:calls"}) {
		t.Fatalf("first=%v second=%v", first.events, second.events)
	}
	newStateSinkFanout().ApplyState("test.local", "calls", nil)
}

func TestWaitingChangeSinkFunc(t *testing.T) {
	var got []string
	sink := waitingChangeSinkFunc(func(domain string) { got = append(got, domain) })
	sink.WaitingChanged("test.local")
	if !reflect.DeepEqual(got, []string{"test.local"}) {
		t.Fatalf("got=%v", got)
	}
	var nilSink waitingChangeSinkFunc
	nilSink.WaitingChanged("ignored")
}

func TestPushDomains(t *testing.T) {
	if got := pushDomains(nil); got != nil {
		t.Fatalf("nil config domains=%v", got)
	}
	cfg := config.Default()
	cfg.Telephony.Domains = nil
	cfg.Telephony.DefaultDomain = ""
	if got := pushDomains(cfg); !reflect.DeepEqual(got, []string{"default"}) {
		t.Fatalf("fallback domains=%v", got)
	}
	cfg.Telephony.DefaultDomain = " Main.Local "
	cfg.Telephony.Domains = []config.Domain{
		{Name: "main.local"},
		{Name: "second.local"},
		{Name: " "},
	}
	if got := pushDomains(cfg); !reflect.DeepEqual(got, []string{"main.local", "second.local"}) {
		t.Fatalf("normalized domains=%v", got)
	}
}
