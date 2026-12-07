package acd

import "context"

type Strategy string

const (
	StrategyLongestIdle Strategy = "longest-idle-agent"
	StrategyRoundRobin  Strategy = "round-robin"
)

type Queue struct {
	ID           uint64
	Domain       string
	Name         string
	Strategy     Strategy
	RingTimeout  int
	RingInterval int
	MaxWait      int
}

type AgentState string

const (
	AgentReady   AgentState = "ready"
	AgentRinging AgentState = "ringing"
	AgentTalking AgentState = "talking"
	AgentWrapUp  AgentState = "wrapup"
	AgentOffline AgentState = "offline"
)

type Agent struct {
	Device string
	State  AgentState
}

type Manager interface {
	Enqueue(ctx context.Context, callID string, queueID string) error
	Cancel(ctx context.Context, callID string) error
}
