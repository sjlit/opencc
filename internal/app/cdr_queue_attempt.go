package app

import (
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
)

// queueAttemptSink adapts ACD queue attempt events to the CDR writer. It must
// stay non-blocking because ACD calls it from queue state transitions.
type queueAttemptSink struct {
	writer *cdr.QueueAttemptWriter
}

func newQueueAttemptSink(writer *cdr.QueueAttemptWriter) *queueAttemptSink {
	return &queueAttemptSink{writer: writer}
}

func (s *queueAttemptSink) EnqueueQueueAttempt(attempt acd.QueueAttempt) {
	if s == nil || s.writer == nil || attempt.ID == "" {
		return
	}
	record := cdr.QueueAttemptRecord{
		ID:                  attempt.ID,
		Domain:              attempt.Domain,
		Node:                attempt.Node,
		CallUUID:            attempt.CallUUID,
		Queue:               attempt.Queue,
		EnqueueEpoch:        epoch(attempt.EnqueuedAt),
		DequeueEpoch:        epoch(attempt.DequeuedAt),
		MaxWaitSeconds:      seconds(attempt.MaxWait),
		ServiceLevelSeconds: seconds(attempt.ServiceLevel),
		Result:              string(attempt.Result),
		AnsweredLegUUID:     attempt.AnsweredLeg,
		Final:               attempt.Final,
	}
	if !attempt.Final {
		record.WaitSeconds = 0
	} else {
		record.WaitSeconds = seconds(attempt.Wait)
	}
	s.writer.Enqueue(record)
}

func epoch(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.Unix()
}

func seconds(value time.Duration) int64 {
	if value <= 0 {
		return 0
	}
	return int64(value / time.Second)
}
