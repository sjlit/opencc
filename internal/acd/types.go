package acd

import (
	"context"
	"time"

	acdmodel "github.com/sjlit/opencc/internal/acd/model"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

// WaitingChangeSink receives a non-blocking notification whenever the set of
// waiting callers in a domain may have changed. The caller re-reads the
// waiting list through the manager; implementations must not block the actor.
type WaitingChangeSink interface {
	WaitingChanged(domain string)
}

type QueueAgentCounts = acdmodel.QueueAgentCounts

type QueueStats = acdmodel.QueueStats

// QueueAttemptResult is the terminal outcome of one queue wait.
type QueueAttemptResult string

const (
	QueueAttemptInProgress  QueueAttemptResult = "in_progress"
	QueueAttemptAnswered    QueueAttemptResult = "answered"
	QueueAttemptAbandoned   QueueAttemptResult = "abandoned"
	QueueAttemptTimeout     QueueAttemptResult = "timeout"
	QueueAttemptOverflow    QueueAttemptResult = "overflow"
	QueueAttemptCanceled    QueueAttemptResult = "canceled"
	QueueAttemptUnavailable QueueAttemptResult = "unavailable"
	QueueAttemptNodeRestart QueueAttemptResult = "node_restart"
	QueueAttemptError       QueueAttemptResult = "error"
)

// QueueAttempt is one queue entry.
type QueueAttempt struct {
	ID            string
	Domain        string
	Node          string
	CallID        string
	QueueName     string
	CallStartedAt time.Time
	EnqueuedAt    time.Time
	DequeuedAt    time.Time
	Wait          time.Duration
	MaxWait       time.Duration
	ServiceLevel  time.Duration
	Result        QueueAttemptResult
	AnsweredLegID string
	UserID        uint64
	DeviceNumber  string
	Finished      bool
}

// QueueAttemptSink receives queue attempt lifecycle events.
type QueueAttemptSink interface {
	EnqueueQueueAttempt(attempt QueueAttempt)
}

type QueueState = acdmodel.QueueState

// Request asks the ACD manager to find an agent for one waiting caller.
type Request struct {
	CallKey       tptypes.CallKey
	CallerLegID   string
	Domain        string
	QueueName     string
	CallStartedAt time.Time
	MaxWait       time.Duration
	// Caller, Callee and Direction are captured from the call snapshot at
	// enqueue time for waiting-call projections. Callers normally leave them
	// empty; the manager fills them when the call snapshot is available.
	Caller    string
	Callee    string
	Direction string
	// Priority callers jump ahead of normal callers within a queue and when
	// the ACD arbitrates between queues. It is used when a released call
	// returns to the queue.
	Priority bool
	// Vars are exported flow variables passed to the offered agent leg.
	Vars map[string]string
	// OnDone is invoked exactly once. In the actor design it runs on the ACD
	// actor goroutine, so implementations must not block.
	OnDone func(error)
}

type WaitingCall = acdmodel.WaitingCall

// AssignedCall reports that an ACD offer successfully started an agent leg.
// The sink is called on the ACD actor goroutine and must not block.
type AssignedCall = acdmodel.AssignedCall

type EndedCall = acdmodel.EndedCall

// AssignmentSink receives live offer/assignment events. Both methods run on
// the ACD actor goroutine and must never block.
type AssignmentSink interface {
	CallAssigned(AssignedCall)
	CallEnded(EndedCall)
}

// Handle is held by the flow to cancel a queue wait. The reason decides how
// the wait is recorded: caller hangup counts as abandoned, a flow-side end
// (watchdog/flow shutdown) counts as canceled.
type Handle interface {
	Cancel(reason CancelReason)
}

// CancelReason explains why a flow cancelled a queue wait.
type CancelReason int

const (
	// CancelByFlow: the flow ended or its watchdog fired; the caller leg
	// may still be alive.
	CancelByFlow CancelReason = iota
	// CancelCallerHangup: the caller leg has already hung up.
	CancelCallerHangup
)

type Manager interface {
	Enqueue(ctx context.Context, req Request) (Handle, error)
	QueueState(ctx context.Context, domain, name string) (QueueState, error)
	// WaitingCalls returns the current queued callers of one domain in queue
	// name and arrival order. Offered waiters are excluded.
	WaitingCalls(ctx context.Context, domain string) ([]WaitingCall, error)
	// ReloadAll replaces the in-memory queue set with defs (the database's
	// complete view): queues absent from defs are removed. generation is the
	// config snapshot generation; a call with a generation not greater than
	// the last applied one is ignored so a stale snapshot cannot resurrect
	// deleted queues. Generation 0 always applies.
	ReloadAll(ctx context.Context, defs []QueueDefinition, generation uint64) error
	Close()
	tptypes.CallEventSink
	CallClosedWithReason(key tptypes.CallKey, reason string)
	MarkNodeRestartCalls(calls map[tptypes.CallKey]struct{})
}
