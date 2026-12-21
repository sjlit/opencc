package model

// AgentStateInterval is one continuous reporting state of an agent. Rows with
// EndedEpoch == 0 are still open; a startup sweep closes stale open rows.
type AgentStateInterval struct {
	ID              uint64 `gorm:"column:id;primaryKey"`
	Domain          string `gorm:"column:domain;size:64;not null;index:idx_agent_intervals_domain_started,priority:1;index:idx_agent_intervals_domain_user_started,priority:1"`
	UserID          uint64 `gorm:"column:user_id;not null;index:idx_agent_intervals_domain_user_started,priority:2"`
	DeviceNumber    string `gorm:"column:device_number;size:64;not null;default:''"`
	State           string `gorm:"column:state;size:32;not null;index:idx_agent_intervals_domain_started,priority:2"`
	PauseReason     string `gorm:"column:pause_reason;size:128;not null;default:''"`
	CallID          string `gorm:"column:call_id;size:64;not null;default:''"`
	StartedEpoch    int64  `gorm:"column:started_epoch;not null;index:idx_agent_intervals_domain_user_started,priority:3;index:idx_agent_intervals_domain_started,priority:3"`
	EndedEpoch      int64  `gorm:"column:ended_epoch;not null;default:0;index:idx_agent_intervals_ended"`
	LastSeenEpoch   int64  `gorm:"column:last_seen_epoch;not null;default:0"`
	DurationSeconds int64  `gorm:"column:duration_seconds;not null;default:0"`
	EndReason       string `gorm:"column:end_reason;size:32;not null;default:''"`
}

func (AgentStateInterval) TableName() string { return "agent_state_intervals" }
