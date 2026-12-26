package model

import "time"

// Queue is one ACD queue definition.
type Queue struct {
	ID                        uint64        `gorm:"column:id;primaryKey;uniqueIndex:uk_queues_domain_id,priority:2"`
	Domain                    string        `gorm:"column:domain;size:64;not null;uniqueIndex:uk_queues_domain_name,priority:1;uniqueIndex:uk_queues_domain_id,priority:1"`
	Name                      string        `gorm:"column:name;size:64;not null;uniqueIndex:uk_queues_domain_name,priority:2"`
	Strategy                  string        `gorm:"column:strategy;size:32;not null"`
	MaxWaitSeconds            int           `gorm:"column:max_wait_seconds;not null"`
	RingTimeoutSeconds        int           `gorm:"column:ring_timeout_seconds;not null"`
	RetryDelaySeconds         int           `gorm:"column:retry_delay_seconds;not null"`
	WrapUpSeconds             int           `gorm:"column:wrap_up_seconds;not null"`
	MaxWaitingCalls           int           `gorm:"column:max_waiting_calls;not null"`
	ServiceLevelTargetSeconds int           `gorm:"column:service_level_target_seconds;not null"`
	MOH                       string        `gorm:"column:moh;size:255;not null"`
	TTSEngine                 string        `gorm:"column:tts_engine;size:32;not null"`
	TTSVoice                  string        `gorm:"column:tts_voice;size:64;not null"`
	AnnounceIntervalSeconds   int           `gorm:"column:announce_interval_seconds;not null"`
	AnnounceTemplate          string        `gorm:"column:announce_template;size:255;not null"`
	DispositionRequired       bool          `gorm:"column:disposition_required;not null;default:false"`
	Enabled                   bool          `gorm:"column:enabled;not null"`
	Revision                  uint64        `gorm:"column:revision;not null"`
	CreatedAt                 time.Time     `gorm:"column:created_at;not null"`
	UpdatedAt                 time.Time     `gorm:"column:updated_at;not null"`
	Members                   []QueueMember `gorm:"foreignKey:QueueID;references:ID;constraint:-"`
	DomainRef                 *Domain       `gorm:"foreignKey:Domain;references:Name;constraint:fk_queues_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Queue) TableName() string { return "queues" }
