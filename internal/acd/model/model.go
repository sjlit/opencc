// Package model contains pure ACD projection types shared with transport and
// realtime consumers without importing the ACD actor/runtime.
package model

import (
	"time"

	"github.com/sjlit/opencc/internal/queue"
)

type QueueAgentCounts struct {
	Total     int `json:"total"`
	Available int `json:"available"`
	NotReady  int `json:"not_ready"`
	Paused    int `json:"paused"`
	WrapUp    int `json:"wrap_up"`
	Busy      int `json:"busy"`
	LoggedOut int `json:"logged_out"`
}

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

type QueueState struct {
	Domain             string           `json:"domain"`
	Name               string           `json:"name"`
	Enabled            bool             `json:"enabled"`
	Strategy           queue.Strategy   `json:"strategy"`
	MaxWaitingCalls    int              `json:"max_waiting_calls"`
	WaitingCalls       int              `json:"waiting_calls"`
	LongestWaitSeconds int64            `json:"longest_wait_seconds"`
	AssignedAgents     int              `json:"assigned_agents"`
	Agents             QueueAgentCounts `json:"agents"`
	Stats              QueueStats       `json:"stats"`
}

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
	EnqueuedAt     time.Time
	WaitSeconds    int64
}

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
