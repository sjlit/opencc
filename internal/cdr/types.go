package cdr

import "context"

type Call struct {
	CallUUID string
	Domain   string
	Caller   string
	Callee   string
	Status   string
}

type Leg struct {
	LegUUID string
	Device  string
	Status  string
}

type Flow struct {
	CallUUID string
	NodeID   string
	Name     string
	Type     string
	Result   string
	Error    string
}

type Sink interface {
	CallStarted(ctx context.Context, call *Call) error
	CallUpdated(ctx context.Context, call *Call) error
	CallFinished(ctx context.Context, call *Call) error
	Flush(ctx context.Context) error
}
