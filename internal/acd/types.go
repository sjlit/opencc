package acd

import (
	"context"
	"errors"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

var (
	ErrQueueUnavailable = errors.New("queue is not available")
	ErrQueueTimeout     = errors.New("queue wait timeout")
	ErrQueueCanceled    = errors.New("queue wait canceled")
)

type Strategy string

const (
	StrategyLongestIdle Strategy = "longest-idle-agent"
	StrategyRoundRobin  Strategy = "round-robin"
)

// Request asks the ACD manager to find an agent for one waiting caller. Agents
// are extension numbers in Domain. OnDone is called exactly once when the
// caller is connected, times out, or is canceled.
type Request struct {
	CallKey     telephony.CallKey
	CallerLeg   string
	Domain      string
	Queue       string
	Agents      []string
	Strategy    Strategy
	MaxWait     time.Duration
	RingTimeout time.Duration
	RetryDelay  time.Duration
	WrapUp      time.Duration
	OnDone      func(error)
}

type Handle interface {
	Cancel()
}

type Manager interface {
	Enqueue(ctx context.Context, req Request) (Handle, error)
	Close()
	telephony.CallEventSink
}
