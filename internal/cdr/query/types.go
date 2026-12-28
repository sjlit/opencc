// Package query contains the pure read/query and annotation models returned
// by the CDR persistence backends. It has no dependency on runtime, storage,
// or transport packages.
package query

import (
	"errors"
	"time"
)

var (
	ErrCDRNotFound  = errors.New("cdr not found")
	ErrCDRAmbiguous = errors.New("cdr call exists on multiple nodes")
)

const (
	DefaultCDRPageSize = 50
	MaxCDRPageSize     = 500
)

// CallDisposition is the wrap-up outcome an agent filed for one call.
type CallDisposition struct {
	ID        uint64
	Domain    string
	Node      string
	CallID    string
	UserID    uint64
	QueueName string
	Code      string
	Label     string
	Note      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CDRCallFilter selects persisted calls for the query API. Domain is required
// and always applied; the rest are optional exact matches. From/To form a
// half-open time range [From, To).
type CDRCallFilter struct {
	Domain                string
	Node                  string
	Caller                string
	Callee                string
	CallerDeviceNumber    string
	LastAgentUserID       uint64
	LastAgentDeviceNumber string
	State                 string
	EndReason             string
	Direction             string
	DispositionCode       string
	From                  time.Time
	To                    time.Time
	Limit                 int
	Offset                int
}

type CDRCall struct {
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
	LastQueueName         string
	State                 string
	EndReason             string
	StartedAt             time.Time
	AnsweredAt            time.Time
	FirstAgentAnsweredAt  time.Time
	HangupAt              time.Time
	BillSeconds           int64
	AgentTalkSeconds      int64
	QueueWaitSeconds      int64
	TransferCount         int
	HangupCause           string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	// Disposition is the wrap-up outcome an agent filed for the call, if any.
	Disposition *CallDisposition
}

type CDRLeg struct {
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
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CDRQueueAttemptFilter selects queue attempts. Domain is required.
type CDRQueueAttemptFilter struct {
	Domain       string
	Node         string
	QueueName    string
	UserID       uint64
	DeviceNumber string
	Result       string
	From         time.Time
	To           time.Time
	Limit        int
	Offset       int
}

type CDRQueueAttempt struct {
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
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
}

type CDRFlow struct {
	Node        string
	RunID       string
	FlowID      string
	FlowVersion int
	FlowNodeID  string
	Seq         int
	Title       string
	Runnable    string
	Arguments   string
	Result      string
	Error       string
	StartedAt   time.Time
	EndedAt     time.Time
}

type CDRCallDetail struct {
	Call          CDRCall
	Legs          []CDRLeg
	QueueAttempts []CDRQueueAttempt
	Flows         []CDRFlow
}

// Report aggregation rows returned by a CDR backend.
type CallRollupAggregate struct {
	Direction                string
	Total                    int64
	SystemAnswered           int64
	Answered                 int64
	BillSeconds              int64
	AgentTalkSeconds         int64
	AnsweredBillSeconds      int64
	AnsweredAgentTalkSeconds int64
}

type QueueRollupAggregate struct {
	QueueName              string
	Result                 string
	Count                  int64
	Finished               int64
	WaitSumSeconds         int64
	WaitCount              int64
	AnsweredWaitSumSeconds int64
	AnsweredCount          int64
	AnsweredWithinTarget   int64
	MaxWaitSeconds         int64
}

type AgentActivityAggregate struct {
	UserID      uint64
	Offered     int64
	Answered    int64
	TalkSeconds int64
}

// AnnotationOutboxItem is one pending disposition projection.
type AnnotationOutboxItem struct {
	Disposition CallDisposition
	Revision    uint64
}
