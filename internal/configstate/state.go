// Package configstate contains the pure public status models for the
// desired-state configuration pipeline.
package configstate

import "time"

// GatewayStatus reports the applied state of the gateway reconciler.
type GatewayStatus struct {
	DesiredGeneration   uint64
	AppliedGeneration   uint64
	Pending             bool
	LastAttemptAt       time.Time
	LastSuccessAt       time.Time
	LastError           string
	ConsecutiveFailures int
}

// ConfigStatus is the public status of the desired-state config pipeline.
type ConfigStatus struct {
	Generation                uint64
	RoutingGeneration         uint64
	QueuesAppliedGeneration   uint64
	GatewaysAppliedGeneration uint64
	Pending                   bool
	LoadedAt                  time.Time
	LastAttemptAt             time.Time
	LastSuccessAt             time.Time
	LastError                 string
	ConsecutiveFailures       int

	Devices        int
	InboundRoutes  int
	Trunks         int
	OutboundRoutes int
	Queues         int
}
