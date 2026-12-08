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
	ReloadQueue(ctx context.Context, domain, name string) error
	Close()
	telephony.CallEventSink
}
