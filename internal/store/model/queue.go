package model

import "time"

// Queue is one ACD queue definition.
type Queue struct {
	ID               uint64        `gorm:"column:id;primaryKey"`
	Domain           string        `gorm:"column:domain;size:64;not null;uniqueIndex:uk_queues_domain_name,priority:1"`
	Name             string        `gorm:"column:name;size:64;not null;uniqueIndex:uk_queues_domain_name,priority:2"`
	Strategy         string        `gorm:"column:strategy;size:32;not null"`
	MaxWait          int           `gorm:"column:max_wait;not null"`
	RingTimeout      int           `gorm:"column:ring_timeout;not null"`
	RetryDelay       int           `gorm:"column:retry_delay;not null"`
	WrapUp           int           `gorm:"column:wrap_up;not null"`
	MaxWaiting       int           `gorm:"column:max_waiting;not null"`
	ServiceLevel     int           `gorm:"column:service_level;not null"`
	MOH              string        `gorm:"column:moh;size:255;not null"`
	TTSEngine        string        `gorm:"column:tts_engine;size:32;not null"`
	TTSVoice         string        `gorm:"column:tts_voice;size:64;not null"`
	AnnounceInterval int           `gorm:"column:announce_interval;not null"`
	AnnounceTemplate string        `gorm:"column:announce_template;size:255;not null"`
	Enabled          bool          `gorm:"column:enabled;not null"`
	Version          uint64        `gorm:"column:version;not null"`
	CreatedAt        time.Time     `gorm:"column:created_at;not null"`
	UpdatedAt        time.Time     `gorm:"column:updated_at;not null"`
	Members          []QueueMember `gorm:"foreignKey:QueueID;references:ID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE"`
}

func (Queue) TableName() string { return "queues" }
