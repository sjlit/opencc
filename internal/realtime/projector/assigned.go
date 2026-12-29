package projector

import (
	"context"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	acdmodel "github.com/sjlit/opencc/internal/acd/model"
	"github.com/sjlit/opencc/internal/events"
)

// AssignedSink adapts ACD successful-offer callbacks into call.assigned
// events. It is invoked on the ACD actor goroutine, so Publish must stay
// non-blocking (the in-memory broker queues the event asynchronously).
type AssignedSink struct {
	publisher events.Publisher
	logger    *slog.Logger
}

func NewAssignedSink(publisher events.Publisher, logger *slog.Logger) *AssignedSink {
	return &AssignedSink{publisher: publisher, logger: logger}
}

func (s *AssignedSink) CallAssigned(info acdmodel.AssignedCall) {
	if s == nil || s.publisher == nil {
		return
	}
	payload := schema.CallAssigned{
		CallID:         info.CallID,
		Node:           info.Node,
		QueueName:      info.QueueName,
		QueueAttemptID: info.QueueAttemptID,
		ConnectID:      info.ConnectID,
		UserID:         info.UserID,
		DeviceNumber:   info.DeviceNumber,
		Caller:         info.Caller,
		Callee:         info.Callee,
		Direction:      info.Direction,
		OfferedAt:      info.OfferedAt,
		Attempt:        info.Attempt,
		EnqueuedAt:     timePtr(info.EnqueuedAt),
		WaitSeconds:    info.WaitSeconds,
	}
	event, err := events.NewEvent(schema.TypeCallAssigned, info.Domain, payload)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("build call.assigned event failed", "error", err)
		}
		return
	}
	if err := s.publisher.Publish(context.Background(), event); err != nil && s.logger != nil {
		s.logger.Debug("publish call.assigned event failed", "error", err)
	}
}

// CallEnded publishes call.hungup for an offer that ended before the agent
// answered/bridged. Answered calls get their hangup from CallEventSink when
// the agent leg ends.
func (s *AssignedSink) CallEnded(info acdmodel.EndedCall) {
	if s == nil || s.publisher == nil {
		return
	}
	assignedAt := info.AssignedAt
	hangupAt := info.HangupAt
	payload := schema.CallHungup{
		CallID:         info.CallID,
		Node:           info.Node,
		QueueName:      info.QueueName,
		QueueAttemptID: info.QueueAttemptID,
		UserID:         info.UserID,
		DeviceNumber:   info.DeviceNumber,
		Caller:         info.Caller,
		Callee:         info.Callee,
		Direction:      info.Direction,
		AssignedAt:     timePtr(assignedAt),
		HangupAt:       timePtr(hangupAt),
		Answered:       false,
		EndReason:      info.EndReason,
	}
	event, err := events.NewEvent(schema.TypeCallHungup, info.Domain, payload)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("build unanswered call.hungup event failed", "error", err)
		}
		return
	}
	if err := s.publisher.Publish(context.Background(), event); err != nil && s.logger != nil {
		s.logger.Debug("publish unanswered call.hungup event failed", "error", err)
	}
}

func timePtr(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copied := value
	return &copied
}
