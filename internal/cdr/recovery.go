package cdr

import "time"

const (
	EndReasonInterrupted = "interrupted"
	CauseProcessRestart  = "PROCESS_RESTART"
	CauseStaleCleanup    = "stale_cleanup"
	ResultInterrupted    = "interrupted"
)

// InterruptedRecord turns an active-call checkpoint into one immutable
// interrupted terminal fact. The started_at/call_month fields are preserved
// so archive retention and reporting attribute the call to its original month.
func InterruptedRecord(record Record, at time.Time, cause string) Record {
	if at.IsZero() {
		at = time.Now()
	}
	if cause == "" {
		cause = CauseProcessRestart
	}
	rec := record
	rec.Call = record.Call
	rec.Legs = append([]LegRecord(nil), record.Legs...)
	rec.Final = true
	rec.FinalizedAt = at
	rec.Call.State = "ended"
	rec.Call.EndReason = EndReasonInterrupted
	if rec.Call.HangupAt.IsZero() {
		rec.Call.HangupAt = at
	}
	if rec.Call.HangupCause == "" {
		rec.Call.HangupCause = cause
	}
	for i := range rec.Legs {
		leg := &rec.Legs[i]
		if leg.HangupAt.IsZero() {
			leg.HangupAt = at
		}
		if leg.HangupCause == "" {
			leg.HangupCause = cause
		}
		if leg.State != "ended" {
			leg.State = "ended"
		}
	}
	return rec
}

// InterruptedQueueAttempt turns an active queue-attempt checkpoint into a
// terminal interrupted fact.
func InterruptedQueueAttempt(record QueueAttemptRecord, at time.Time) QueueAttemptRecord {
	if at.IsZero() {
		at = time.Now()
	}
	rec := record
	rec.Finished = true
	rec.Result = ResultInterrupted
	rec.FinalizedAt = at
	if rec.DequeuedAt.IsZero() {
		rec.DequeuedAt = at
	}
	if rec.WaitSeconds <= 0 && !rec.EnqueuedAt.IsZero() && at.After(rec.EnqueuedAt) {
		rec.WaitSeconds = int64(at.Sub(rec.EnqueuedAt) / time.Second)
	}
	if rec.CallStartedAt.IsZero() {
		rec.CallStartedAt = rec.EnqueuedAt
	}
	return rec
}
