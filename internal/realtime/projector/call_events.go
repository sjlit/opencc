package projector

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	teltypes "github.com/sjlit/opencc/internal/telephony/types"

	"github.com/sjlit/opencc/internal/events"
)

// CallEventSink derives call.answered and call.hungup events from immutable
// CallInfo snapshots. CallSink callbacks run on the Call actor goroutines;
// the sink only updates small in-memory tracking structures and publishes
// non-blocking events.
type CallEventSink struct {
	publisher events.Publisher
	logger    *slog.Logger

	mu     sync.Mutex
	tracks map[callTrackKey]*callTrack
}

type callTrackKey struct {
	node string
	id   string
}

type callTrack struct {
	answered map[string]bool
	hungup   map[string]bool
}

func NewCallEventSink(publisher events.Publisher, logger *slog.Logger) *CallEventSink {
	return &CallEventSink{
		publisher: publisher,
		logger:    logger,
		tracks:    make(map[callTrackKey]*callTrack),
	}
}

// CallUpdated implements teltypes.CallSink.
func (s *CallEventSink) CallUpdated(info teltypes.CallInfo) {
	s.handle(info, false)
}

// CallClosed implements teltypes.CallSink.
func (s *CallEventSink) CallClosed(info teltypes.CallInfo) {
	s.handle(info, true)
}

func (s *CallEventSink) handle(info teltypes.CallInfo, closed bool) {
	if s == nil || s.publisher == nil {
		return
	}
	key := callTrackKey{node: info.Node, id: info.CallID}
	var out []events.Event

	s.mu.Lock()
	track := s.tracks[key]
	if track == nil {
		track = &callTrack{
			answered: make(map[string]bool),
			hungup:   make(map[string]bool),
		}
		if !closed {
			s.tracks[key] = track
		}
	}
	for _, leg := range info.Legs {
		if leg.UserID == 0 || leg.LegID == "" {
			continue
		}
		if leg.AnsweredAt != nil && !track.answered[leg.LegID] {
			track.answered[leg.LegID] = true
			if event, err := callAnsweredEvent(info, leg); err == nil {
				out = append(out, event)
			}
		}
		// Answered agent legs are owned by this sink. Unanswered offers
		// (including bridge failures) are finalized by ACD's assignment sink
		// so the hangup is emitted even when no agent channel was created.
		ended := leg.State == string(teltypes.LegEnded) || leg.HangupAt != nil || leg.DestroyedAt != nil
		if ended && leg.AnsweredAt != nil && !track.hungup[leg.LegID] {
			track.hungup[leg.LegID] = true
			if event, err := callHungupEvent(info, leg); err == nil {
				out = append(out, event)
			}
		}
	}
	if closed {
		// Finalize any answered agent leg that disappeared through a
		// call-close path without an ended leg snapshot. Unanswered offers
		// are finalized by ACD.
		for _, leg := range info.Legs {
			if leg.UserID == 0 || leg.LegID == "" || leg.AnsweredAt == nil || track.hungup[leg.LegID] {
				continue
			}
			track.hungup[leg.LegID] = true
			if event, err := callHungupEvent(info, leg); err == nil {
				out = append(out, event)
			}
		}
		delete(s.tracks, key)
	}
	s.mu.Unlock()

	for _, event := range out {
		if err := s.publisher.Publish(context.Background(), event); err != nil && s.logger != nil {
			s.logger.Debug("publish call event failed", "type", event.Type, "error", err)
		}
	}
}

func callAnsweredEvent(info teltypes.CallInfo, leg teltypes.LegInfo) (events.Event, error) {
	payload := schema.CallAnswered{
		CallID:         info.CallID,
		Node:           info.Node,
		QueueName:      leg.QueueName,
		QueueAttemptID: leg.QueueAttemptID,
		UserID:         leg.UserID,
		DeviceNumber:   leg.DeviceNumber,
		LegID:          leg.LegID,
		Caller:         info.Caller,
		Callee:         info.Callee,
		Direction:      eventDirection(info, leg),
		AnsweredAt:     *leg.AnsweredAt,
	}
	return events.NewEvent(schema.TypeCallAnswered, info.Domain, payload)
}

func callHungupEvent(info teltypes.CallInfo, leg teltypes.LegInfo) (events.Event, error) {
	answeredAt := copyTime(leg.AnsweredAt)
	hangupAt := firstTime(leg.HangupAt, leg.DestroyedAt, info.HangupAt)
	var talkSeconds int64
	if answeredAt != nil && hangupAt != nil {
		if d := hangupAt.Sub(*answeredAt); d > 0 {
			talkSeconds = int64(d / time.Second)
		}
	}
	var assignedAt *time.Time
	if !leg.StartedAt.IsZero() {
		started := leg.StartedAt
		assignedAt = &started
	}
	cause := leg.HangupCause
	if cause == "" {
		cause = info.HangupCause
	}
	payload := schema.CallHungup{
		CallID:         info.CallID,
		Node:           info.Node,
		QueueName:      leg.QueueName,
		QueueAttemptID: leg.QueueAttemptID,
		UserID:         leg.UserID,
		DeviceNumber:   leg.DeviceNumber,
		LegID:          leg.LegID,
		Caller:         info.Caller,
		Callee:         info.Callee,
		Direction:      eventDirection(info, leg),
		AssignedAt:     assignedAt,
		AnsweredAt:     answeredAt,
		HangupAt:       hangupAt,
		TalkSeconds:    talkSeconds,
		Answered:       answeredAt != nil,
		EndReason:      info.EndReason,
		HangupCause:    cause,
	}
	return events.NewEvent(schema.TypeCallHungup, info.Domain, payload)
}

func eventDirection(info teltypes.CallInfo, leg teltypes.LegInfo) string {
	if leg.Direction != "" {
		return leg.Direction
	}
	return info.Direction
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func firstTime(values ...*time.Time) *time.Time {
	for _, value := range values {
		if value != nil {
			return copyTime(value)
		}
	}
	return nil
}
