package cdr

import "context"

type CallRecord struct {
	Node                  string
	CallUUID              string
	Domain                string
	Direction             string
	Caller                string
	Callee                string
	Device                string
	LastAgent             string
	LastQueue             string
	Status                string
	EndReason             string
	StartEpoch            int64
	AnswerEpoch           int64
	FirstAgentAnswerEpoch int64
	HangupEpoch           int64
	BillSeconds           int64
	AgentTalkSeconds      int64
	QueueWaitSeconds      int64
	TransferCount         int
	HangupCause           string
}

type LegRecord struct {
	Node           string
	CallUUID       string
	LegUUID        string
	Domain         string
	Device         string
	Role           string
	Trunk          string
	Gateway        string
	Direction      string
	Status         string
	QueueAttemptID string
	Queue          string
	RecordingID    string
	Primary        bool
	StartEpoch     int64
	AnswerEpoch    int64
	BridgedEpoch   int64
	HangupEpoch    int64
	BillSeconds    int64
	HangupCause    string
}

// QueueAttemptRecord is one queue wait from enqueue to answer, abandon,
// timeout, overflow, or cancellation.
type QueueAttemptRecord struct {
	ID                  string
	Domain              string
	Node                string
	CallUUID            string
	Queue               string
	EnqueueEpoch        int64
	DequeueEpoch        int64
	WaitSeconds         int64
	MaxWaitSeconds      int64
	ServiceLevelSeconds int64
	Result              string
	AnsweredLegUUID     string
	Final               bool
}

type Record struct {
	Call CallRecord
	Legs []LegRecord
	// Final marks the last snapshot of a call. Final records are never
	// evicted when the in-memory retry buffer is full.
	Final bool
}

// Repository persists one call and its current legs. Implementations must be
// idempotent: a call can be written multiple times as its state changes.
type Repository interface {
	UpsertCall(ctx context.Context, call CallRecord, legs []LegRecord) error
}

// BatchRepository is an optional optimization. When implemented, the writer
// persists a whole flush batch in one transaction instead of one transaction
// per call.
type BatchRepository interface {
	UpsertCalls(ctx context.Context, records []Record) error
}

// QueueAttemptRepository persists queue attempts. Implementations must be
// idempotent because the async writer retries failed batches.
type QueueAttemptRepository interface {
	UpsertQueueAttempt(ctx context.Context, record QueueAttemptRecord) error
	UpsertQueueAttempts(ctx context.Context, records []QueueAttemptRecord) error
}
