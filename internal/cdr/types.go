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
	CallStartedAt             time.Time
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
	FinalizedAt               time.Time
}

type Record struct {
	Call CallRecord
	Legs []LegRecord
	// Final marks the terminated call fact. Progress snapshots live in the
	// control-plane checkpoint table and are never sent to the CDR archive.
	Final bool
	// FinalizedAt is the immutable event timestamp assigned once when the
	// call reaches its terminal state. Retries reuse it so archive rows and
	// versions stay byte-for-byte identical.
	FinalizedAt time.Time
}

// Repository appends one immutable final call fact and its final legs.
// Implementations must be idempotent: retries of the same fact are ignored.
type Repository interface {
	AppendFinalCall(ctx context.Context, record Record) error
}

// BatchRepository appends a batch of immutable final call facts. When
// implemented, the writer persists a whole flush batch at once.
type BatchRepository interface {
	AppendFinalCalls(ctx context.Context, records []Record) error
}

// QueueAttemptRepository appends terminal queue attempt facts. Implementations
// must be idempotent because the async writer retries failed batches.
type QueueAttemptRepository interface {
	AppendFinalQueueAttempt(ctx context.Context, record QueueAttemptRecord) error
	AppendFinalQueueAttempts(ctx context.Context, records []QueueAttemptRecord) error
}
