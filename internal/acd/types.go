package acd

import (
	"context"
	"errors"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

var (
	ErrQueueUnavailable = errors.New("queue is not available")
	ErrQueueNotFound    = errors.New("queue not found")
	ErrQueueExists      = errors.New("queue already exists")
	ErrQueueFull        = errors.New("queue is full")
	ErrQueueTimeout     = errors.New("queue wait timeout")
	ErrQueueCanceled    = errors.New("queue wait canceled")
)

// QueueMember is one user in a queue. Penalty is ordered ascending: a lower
// number is selected before a higher one.
type QueueMember struct {
	UserID  uint64 `json:"user_id"`
	Penalty int    `json:"penalty"`
	Enabled bool   `json:"enabled"`
}

// QueueDefinition is the immutable configuration snapshot used by ACD. A
// definition belongs to exactly one domain; there is no cross-domain fallback.
type QueueDefinition struct {
	Domain             string        `json:"domain"`
	Name               string        `json:"name"`
	Revision           uint64        `json:"revision"`
	Strategy           Strategy      `json:"strategy"`
	MaxWait            time.Duration `json:"-"`
	RingTimeout        time.Duration `json:"-"`
	RetryDelay         time.Duration `json:"-"`
	WrapUp             time.Duration `json:"-"`
	MaxWaitingCalls    int           `json:"max_waiting_calls"`
	ServiceLevelTarget time.Duration `json:"-"`
	MOH                string        `json:"moh"`
	TTSEngine          string        `json:"tts_engine"`
	TTSVoice           string        `json:"tts_voice"`
	AnnounceTemplate   string        `json:"announce_template"`
	AnnounceInterval   time.Duration `json:"-"`
	// DispositionRequired makes the agent pick a disposition code before the
	// wrap-up of a call from this queue can be finished.
	DispositionRequired bool          `json:"disposition_required"`
	Enabled             bool          `json:"enabled"`
	Members             []QueueMember `json:"members"`
}

// WaitingChangeSink receives a non-blocking notification whenever the set of
// waiting callers in a domain may have changed. The caller re-reads the
// waiting list through the manager; implementations must not block the actor.
type WaitingChangeSink interface {
	WaitingChanged(domain string)
}

type Strategy string

const (
	StrategyLongestIdle   Strategy = "longest_idle_agent"
	StrategyRoundRobin    Strategy = "round_robin"
	StrategyFewestCalls   Strategy = "fewest_calls"
	StrategyLeastTalkTime Strategy = "least_talk_time"
	StrategyRandom        Strategy = "random"
)

// QueueAgentCounts summarizes the live state of the enabled members of one
// queue. Agents are users; device state is resolved through the telephony Runtime.
type QueueAgentCounts struct {
	Total     int `json:"total"`
	Available int `json:"available"`
	NotReady  int `json:"not_ready"`
	Paused    int `json:"paused"`
	WrapUp    int `json:"wrap_up"`
	Busy      int `json:"busy"`
	LoggedOut int `json:"logged_out"`
}

// QueueStats are process-lifetime counters for one queue.
type QueueStats struct {
	Enqueued    uint64 `json:"enqueued"`
	Answered    uint64 `json:"answered"`
	Abandoned   uint64 `json:"abandoned"`
	Canceled    uint64 `json:"canceled"`
	Timeout     uint64 `json:"timeout"`
	Overflow    uint64 `json:"overflow"`
	Unavailable uint64 `json:"unavailable"`
	NodeRestart uint64 `json:"node_restart"`
}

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

// QueueState is the live state snapshot returned by the queue state API.
type QueueState struct {
	Domain             string           `json:"domain"`
	Name               string           `json:"name"`
	Enabled            bool             `json:"enabled"`
	Strategy           Strategy         `json:"strategy"`
	MaxWaitingCalls    int              `json:"max_waiting_calls"`
	WaitingCalls       int              `json:"waiting_calls"`
	LongestWaitSeconds int64            `json:"longest_wait_seconds"`
	AssignedAgents     int              `json:"assigned_agents"`
	Agents             QueueAgentCounts `json:"agents"`
	Stats              QueueStats       `json:"stats"`
}

// Request asks the ACD manager to find an agent for one waiting caller.
type Request struct {
	CallKey       telephony.CallKey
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

// WaitingCall is one caller currently waiting (phaseQueued) in a queue.
// Offered waiters are no longer part of the waiting projection.
type WaitingCall struct {
	CallID         string
	Node           string
	QueueAttemptID string
	QueueName      string
	Caller         string
	Callee         string
	Direction      string
	EnqueuedAt     time.Time
	MaxWait        time.Duration
	Sequence       uint64
}

// AssignedCall reports that an ACD offer successfully started an agent leg.
// The sink is called on the ACD actor goroutine and must not block.
type AssignedCall struct {
	Domain         string
	QueueName      string
	QueueAttemptID string
	ConnectID      string
	CallID         string
	Node           string
	UserID         uint64
	DeviceNumber   string
	Caller         string
	Callee         string
	Direction      string
	OfferedAt      time.Time
	Attempt        uint64
	// EnqueuedAt is when this caller joined the queue; WaitSeconds is how long
	// they had waited when the offer started.
	EnqueuedAt  time.Time
	WaitSeconds int64
}

// EndedCall reports that an offered agent did not bridge this call (no
// answer, reject/busy, cancel, timeout or bridge failure). The sink publishes
// a call.hungup with answered=false so a client that saw call.assigned can
// clear its ringing state even when no agent leg was ever created.
type EndedCall struct {
	Domain         string
	QueueName      string
	QueueAttemptID string
	CallID         string
	Node           string
	UserID         uint64
	DeviceNumber   string
	Caller         string
	Callee         string
	Direction      string
	AssignedAt     time.Time
	HangupAt       time.Time
	EndReason      string
}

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
	telephony.CallEventSink
	CallClosedWithReason(key telephony.CallKey, reason string)
	MarkNodeRestartCalls(calls map[telephony.CallKey]struct{})
}
