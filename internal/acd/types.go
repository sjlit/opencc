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

// QueueMember is one agent in a queue. Penalty is ordered ascending: a lower
// number is selected before a higher one. Node is reserved for future FS-node
// affinity and is intentionally not used by the current scheduler.
type QueueMember struct {
	Extension string `json:"extension"`
	Penalty   int    `json:"penalty"`
	Enabled   bool   `json:"enabled"`
}

// QueueDefinition is the immutable configuration snapshot used by ACD. A
// definition belongs to exactly one domain; there is no cross-domain fallback.
type QueueDefinition struct {
	Domain           string        `json:"domain"`
	Name             string        `json:"name"`
	Version          uint64        `json:"version"`
	Strategy         Strategy      `json:"strategy"`
	MaxWait          time.Duration `json:"-"`
	RingTimeout      time.Duration `json:"-"`
	RetryDelay       time.Duration `json:"-"`
	WrapUp           time.Duration `json:"-"`
	MaxWaiting       int           `json:"max_waiting"`
	ServiceLevel     time.Duration `json:"-"`
	MOH              string        `json:"moh"`
	TTSEngine        string        `json:"tts_engine"`
	TTSVoice         string        `json:"tts_voice"`
	AnnounceTemplate string        `json:"announce_template"`
	AnnounceInterval time.Duration `json:"-"`
	Enabled          bool          `json:"enabled"`
	Members          []QueueMember `json:"members"`
}

// QueueProvider loads queue configurations from a repository. Implementations
// must return ErrQueueNotFound when the domain/name pair does not exist.
type QueueProvider interface {
	LoadQueue(ctx context.Context, domain, name string) (*QueueDefinition, error)
	ListQueues(ctx context.Context, domain string) ([]QueueDefinition, error)
}

type Strategy string

const (
	StrategyLongestIdle Strategy = "longest-idle-agent"
	StrategyRoundRobin  Strategy = "round-robin"
)

// QueueAgentCounts summarizes the live state of the enabled members of one
// queue. Agents are counted from DeviceRegistry, so the numbers include direct
// calls and manual pause state.
type QueueAgentCounts struct {
	Total     int `json:"total"`
	Available int `json:"available"`
	NotReady  int `json:"not_ready"`
	Paused    int `json:"paused"`
	WrapUp    int `json:"wrap_up"`
	Busy      int `json:"busy"`
	LoggedOut int `json:"logged_out"`
}

// QueueStats are process-lifetime counters for one queue. They reset when the
// queue is removed/recreated or the service restarts; persistent reporting is
// out of scope for the MVP.
type QueueStats struct {
	Offered   uint64 `json:"offered"`
	Answered  uint64 `json:"answered"`
	Abandoned uint64 `json:"abandoned"`
	Timeout   uint64 `json:"timeout"`
	Overflow  uint64 `json:"overflow"`
}

// QueueAttemptResult is the terminal outcome of one queue wait.
type QueueAttemptResult string

const (
	QueueAttemptInProgress QueueAttemptResult = "in_progress"
	QueueAttemptAnswered   QueueAttemptResult = "answered"
	QueueAttemptAbandoned  QueueAttemptResult = "abandoned"
	QueueAttemptTimeout    QueueAttemptResult = "timeout"
	QueueAttemptOverflow   QueueAttemptResult = "overflow"
	QueueAttemptCanceled   QueueAttemptResult = "canceled"
	QueueAttemptError      QueueAttemptResult = "error"
)

// QueueAttempt is one queue entry. EnqueuedAt/DequeuedAt and Wait are filled
// by the ACD manager; the sink must be non-blocking because it is called from
// queue state transitions.
type QueueAttempt struct {
	ID           string
	Domain       string
	Node         string
	CallUUID     string
	Queue        string
	EnqueuedAt   time.Time
	DequeuedAt   time.Time
	Wait         time.Duration
	MaxWait      time.Duration
	ServiceLevel time.Duration
	Result       QueueAttemptResult
	AnsweredLeg  string
	Final        bool
}

// QueueAttemptSink receives queue attempt lifecycle events. Implementations
// must not block.
type QueueAttemptSink interface {
	EnqueueQueueAttempt(attempt QueueAttempt)
}

// QueueState is the live state snapshot returned by the queue state API.
type QueueState struct {
	Domain             string           `json:"domain"`
	Name               string           `json:"name"`
	Enabled            bool             `json:"enabled"`
	Strategy           Strategy         `json:"strategy"`
	Waiting            int              `json:"waiting"`
	LongestWaitSeconds int64            `json:"longest_wait_seconds"`
	Assigned           int              `json:"assigned"`
	Agents             QueueAgentCounts `json:"agents"`
	Stats              QueueStats       `json:"stats"`
}

// Request asks the ACD manager to find an agent for one waiting caller. The
// queue definition supplies members, strategy and timing; MaxWait is an
// optional per-call override. OnDone is called exactly once when the caller is
// connected, times out, is canceled, or the queue becomes unavailable.
type Request struct {
	CallKey   telephony.CallKey
	CallerLeg string
	Domain    string
	Queue     string
	MaxWait   time.Duration
	OnDone    func(error)
}

type Handle interface {
	Cancel()
}

type Manager interface {
	Enqueue(ctx context.Context, req Request) (Handle, error)
	QueueState(ctx context.Context, domain, name string) (QueueState, error)
	ReloadQueue(ctx context.Context, domain, name string) error
	Close()
	telephony.CallEventSink
}
