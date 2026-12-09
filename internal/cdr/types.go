package cdr

import "context"

type CallRecord struct {
	Node        string
	CallUUID    string
	Domain      string
	Direction   string
	Caller      string
	Callee      string
	Device      string
	Status      string
	StartEpoch  int64
	AnswerEpoch int64
	HangupEpoch int64
	BillSeconds int64
	HangupCause string
}

type LegRecord struct {
	Node        string
	CallUUID    string
	LegUUID     string
	Domain      string
	Device      string
	Direction   string
	Status      string
	StartEpoch  int64
	AnswerEpoch int64
	HangupEpoch int64
	HangupCause string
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
