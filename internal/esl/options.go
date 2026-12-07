package esl

import (
	"log/slog"
	"time"
)

type Options struct {
	Name             string
	Addr             string
	Password         string
	EventBuffer      int
	WriterPool       int
	CommandTimeout   time.Duration
	HeartbeatTimeout time.Duration
	ReconnectMin     time.Duration
	ReconnectMax     time.Duration
	Logger           *slog.Logger
}

func (o Options) withDefaults() Options {
	if o.EventBuffer <= 0 {
		o.EventBuffer = 4096
	}
	if o.WriterPool <= 0 {
		o.WriterPool = 4
	}
	if o.CommandTimeout <= 0 {
		o.CommandTimeout = 2 * time.Second
	}
	if o.ReconnectMin <= 0 {
		o.ReconnectMin = time.Second
	}
	if o.ReconnectMax <= 0 {
		o.ReconnectMax = 10 * time.Second
	}
	if o.ReconnectMax < o.ReconnectMin {
		o.ReconnectMax = o.ReconnectMin
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}
