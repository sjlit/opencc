package ingest

import (
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/timebase"
)

// AttemptWriter persists finalized queue attempts.
type AttemptWriter interface {
	Enqueue(record cdr.QueueAttemptRecord) error
}

// AttemptCheckpointer keeps the active queue-attempt checkpoint in sync with
// the durable attempt fact.
type AttemptCheckpointer interface {
	EnqueueQueueAttempt(record cdr.QueueAttemptRecord)
	ClearQueueAttempt(id string)
}

// QueueAttemptSink adapts ACD queue attempt events to the CDR writer and the
// active-attempt checkpoint writer. It must stay non-blocking because ACD
// calls it from queue state transitions.
type QueueAttemptSink struct {
	writer      AttemptWriter
	checkpoints AttemptCheckpointer
}

func NewQueueAttemptSink(writer AttemptWriter, checkpoints ...AttemptCheckpointer) *QueueAttemptSink {
	s := &QueueAttemptSink{writer: writer}
	if len(checkpoints) > 0 {
		s.checkpoints = checkpoints[0]
	}
	return s
}

func (s *QueueAttemptSink) EnqueueQueueAttempt(attempt acd.QueueAttempt) {
	if s == nil || s.writer == nil || attempt.ID == "" {
		return
	}
	record := cdr.QueueAttemptRecord{
		ID:                        attempt.ID,
		Domain:                    attempt.Domain,
		Node:                      attempt.Node,
		CallID:                    attempt.CallID,
		QueueName:                 attempt.QueueName,
		CallStartedAt:             timebase.In(attempt.CallStartedAt),
		EnqueuedAt:                timebase.In(attempt.EnqueuedAt),
		DequeuedAt:                timebase.In(attempt.DequeuedAt),
		MaxWaitSeconds:            seconds(attempt.MaxWait),
		ServiceLevelTargetSeconds: seconds(attempt.ServiceLevel),
		Result:                    string(attempt.Result),
		AnsweredLegID:             attempt.AnsweredLegID,
		AnsweredDeviceNumber:      attempt.DeviceNumber,
		AnsweredUserID:            attempt.UserID,
		Finished:                  attempt.Finished,
	}
	if !attempt.Finished {
		record.WaitSeconds = 0
		if s.checkpoints != nil {
			s.checkpoints.EnqueueQueueAttempt(record)
		}
		return
	}
	record.WaitSeconds = seconds(attempt.Wait)
	if record.FinalizedAt.IsZero() {
		if !record.DequeuedAt.IsZero() {
			record.FinalizedAt = record.DequeuedAt
		} else {
			record.FinalizedAt = timebase.Now()
		}
	}
	if err := s.writer.Enqueue(record); err == nil && s.checkpoints != nil {
		s.checkpoints.ClearQueueAttempt(record.ID)
	}
}

func seconds(value time.Duration) int64 {
	if value <= 0 {
		return 0
	}
	return int64(value / time.Second)
}
