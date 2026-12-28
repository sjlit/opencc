// Package facts contains the pure report data model: persisted agent-state
// intervals, CDR report projections, query/result structures, and rollup
// rows. It has no dependency on telephony, events, storage, or the report
// runtime.
package facts

import "time"

// StateInterval is one persisted agent reporting state segment.
type StateInterval struct {
	ID              uint64
	Domain          string
	UserID          uint64
	DeviceNumber    string
	State           string
	PauseReason     string
	CallID          string
	StartedAt       time.Time
	EndedAt         time.Time
	LastSeenAt      time.Time
	DurationSeconds int64
	EndReason       string
}

// CallRow is the minimal CDR call projection needed by reports.
type CallRow struct {
	StartedAt            time.Time
	Direction            string
	AnsweredAt           time.Time
	FirstAgentAnsweredAt time.Time
	BillSeconds          int64
	AgentTalkSeconds     int64
}

// QueueAttemptRow is the minimal CDR queue attempt projection needed by
// queue reports, attributed by EnqueuedAt in the system time zone.
type QueueAttemptRow struct {
	QueueName                 string
	EnqueuedAt                time.Time
	WaitSeconds               int64
	ServiceLevelTargetSeconds int64
	Result                    string
	Finished                  bool
}

// AgentLegRow is the minimal CDR agent leg projection needed by agent
// reports. QueueAttemptID/QueueName identify queue-related legs.
type AgentLegRow struct {
	UserID         uint64
	CallID         string
	DeviceNumber   string
	QueueAttemptID string
	QueueName      string
	StartedAt      time.Time
	AnsweredAt     time.Time
	BillSeconds    int64
}

// UserRow is the agent directory entry used in report output.
type UserRow struct {
	UserID      uint64
	Username    string
	DisplayName string
	Enabled     bool
}

const (
	RollupKindCalls         = "calls"
	RollupKindQueues        = "queues"
	RollupKindAgentState    = "agent_state"
	RollupKindAgentActivity = "agent_activity"
)

// RollupKinds is the complete set of report rollup families.
var RollupKinds = []string{
	RollupKindCalls,
	RollupKindQueues,
	RollupKindAgentState,
	RollupKindAgentActivity,
}

// BucketTask is one claimed closed-hour rebuild job.
type BucketTask struct {
	Kind        string
	Domain      string
	BucketStart time.Time
	Revision    uint64
	ClaimedBy   string
}

// ReportWindow describes the closed hourly range currently readable for one
// report kind and domain. Both bounds are exclusive/inclusive as follows:
// StartAt is the earliest published boundary and DataUntil is the exclusive end.
type ReportWindow struct {
	StartAt     time.Time
	DataUntil   time.Time
	Initialized bool
	Backfilling bool
}

// RollupBucketState is the version snapshot used to verify a report read did
// not race with a dirty write or a worker rebuild.
type RollupBucketState struct {
	BucketStart   time.Time
	Status        string
	Revision      uint64
	BuiltRevision uint64
}

// Rollup rows are the pre-aggregated hourly facts produced by the rollup
// worker and consumed by report queries.
type CallRollupRow struct {
	BucketStart              time.Time
	Direction                string
	Total                    int64
	SystemAnswered           int64
	Answered                 int64
	AnsweredBillSeconds      int64
	AnsweredAgentTalkSeconds int64
	BillSeconds              int64
	AgentTalkSeconds         int64
}

type QueueRollupRow struct {
	BucketStart            time.Time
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

type AgentStateRollupRow struct {
	BucketStart    time.Time
	UserID         uint64
	State          string
	PauseReason    string
	DurationMillis int64
}

type AgentActivityRollupRow struct {
	BucketStart   time.Time
	UserID        uint64
	Offered       int64
	Answered      int64
	AnsweredCalls int64
	TalkSeconds   int64
}
