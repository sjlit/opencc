package telephony

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

type recordingEventSink struct {
	mutex  sync.Mutex
	events []string
	closed []CallKey
}

func (s *recordingEventSink) CallEvent(_ CallKey, event *esl.Event) {
	s.mutex.Lock()
	s.events = append(s.events, event.Name())
	s.mutex.Unlock()
}

func (s *recordingEventSink) CallClosed(key CallKey) {
	s.mutex.Lock()
	s.closed = append(s.closed, key)
	s.mutex.Unlock()
}

func TestManagerEventSink(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())
	sink := &recordingEventSink{}
	mgr.SetEventSink(sink)
	defer mgr.Close()

	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_ANSWER", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", "leg-1", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool {
		sink.mutex.Lock()
		defer sink.mutex.Unlock()
		return len(sink.closed) == 1
	})
	sink.mutex.Lock()
	defer sink.mutex.Unlock()
	if len(sink.events) != 4 {
		t.Fatalf("events = %v", sink.events)
	}
	if sink.closed[0] != (CallKey{Node: "fs1", ID: "call-1"}) {
		t.Fatalf("closed = %+v", sink.closed)
	}
}

func TestManagerEventSinkFanout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())
	first := &recordingEventSink{}
	second := &recordingEventSink{}
	mgr.SetEventSink(first)
	mgr.AddEventSink(second)
	defer mgr.Close()

	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", "leg-1", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool {
		first.mutex.Lock()
		firstClosed := len(first.closed)
		first.mutex.Unlock()
		second.mutex.Lock()
		secondClosed := len(second.closed)
		second.mutex.Unlock()
		return firstClosed == 1 && secondClosed == 1
	})
	for name, sink := range map[string]*recordingEventSink{"first": first, "second": second} {
		sink.mutex.Lock()
		events := append([]string(nil), sink.events...)
		sink.mutex.Unlock()
		if len(events) != 3 {
			t.Fatalf("%s events = %v", name, events)
		}
	}
}
