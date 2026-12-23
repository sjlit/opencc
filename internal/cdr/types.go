package cdr

import (
	"context"
	"time"
)

type CallRecord struct {
	Node                  string
	CallID                string
	Domain                string
	Direction             string
	Caller                string
	Callee                string
	CallerDeviceNumber    string
	LastAgentUserID       uint64
	LastAgentUsername     string
	LastAgentDeviceNumber string
	State                 string
	EndReason             string
	StartedAt             time.Time
	AnsweredAt            time.Time
	FirstAgentAnsweredAt  time.Time
	HangupAt              time.Time
	BillSeconds           int64
	AgentTalkSeconds      int64
	TransferCount         int
	HangupCause           string
}

type LegRecord struct {
	Node           string
	CallID         string
	LegID          string
	Domain         string
	DeviceNumber   string
	UserID         uint64
	LegRole        string
	TrunkName      string
	GatewayName    string
	Direction      string
	State          string
	QueueAttemptID string
	QueueName      string
	RecordingID    string
	Primary        bool
	StartedAt      time.Time
	AnsweredAt     time.Time
	BridgedAt      time.Time
	HangupAt       time.Time
	BillSeconds    int64
	HangupCause    string
}

// QueueAttemptRecord is one queue wait from enqueue to answer, abandon,
// timeout, overflow, unavailability, or cancellation.
type QueueAttemptRecord struct {
	ID                        string
	Domain                    string
	Node                      string
	CallID                    string
	QueueName                 string
	EnqueuedAt                time.Time
	DequeuedAt                time.Time
	WaitSeconds               int64
	MaxWaitSeconds            int64
	ServiceLevelTargetSeconds int64
	Result                    string
	AnsweredLegID             string
	AnsweredDeviceNumber      string
	AnsweredUserID            uint64
	Finished                  bool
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
