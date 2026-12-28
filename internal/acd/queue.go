package acd

import (
	"strings"

	"github.com/sjlit/opencc/internal/queue"
)

type (
	QueueMember     = queue.QueueMember
	QueueDefinition = queue.QueueDefinition
	Strategy        = queue.Strategy
)

const (
	StrategyLongestIdle   = queue.StrategyLongestIdle
	StrategyRoundRobin    = queue.StrategyRoundRobin
	StrategyFewestCalls   = queue.StrategyFewestCalls
	StrategyLeastTalkTime = queue.StrategyLeastTalkTime
	StrategyRandom        = queue.StrategyRandom

	defaultMaxWait     = queue.DefaultMaxWait
	defaultRingTimeout = queue.DefaultRingTimeout
	defaultRetryDelay  = queue.DefaultRetryDelay
	MaxQueueWait       = queue.MaxQueueWait
	maxRingTimeout     = queue.MaxRingTimeout
	maxRetryDelay      = queue.MaxRetryDelay
	maxWrapUp          = queue.MaxWrapUp

	queueMOHNone = queue.MOHNone

	defaultQueueMOH      = queue.DefaultMOH
	defaultTTSEngine     = queue.DefaultTTSEngine
	defaultAnnounceText  = queue.DefaultAnnounceText
	maxQueueWaitingCalls = queue.MaxQueueWaitingCalls
)

var (
	ErrQueueUnavailable = queue.ErrQueueUnavailable
	ErrQueueNotFound    = queue.ErrQueueNotFound
	ErrQueueExists      = queue.ErrQueueExists
	ErrQueueFull        = queue.ErrQueueFull
	ErrQueueTimeout     = queue.ErrQueueTimeout
	ErrQueueCanceled    = queue.ErrQueueCanceled
)

func ValidQueueName(name string) bool { return queue.ValidQueueName(name) }

func NormalizeQueueDefinition(def *QueueDefinition) error {
	return queue.NormalizeQueueDefinition(def)
}

func queueMediaSound(moh string) string {
	moh = strings.TrimSpace(moh)
	if moh == "" || strings.EqualFold(moh, queue.MOHNone) {
		return ""
	}
	return moh
}
