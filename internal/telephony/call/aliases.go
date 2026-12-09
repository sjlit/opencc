package call

import (
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	State         = types.State
	LegState      = types.LegState
	CallKey       = types.CallKey
	LegKey        = types.LegKey
	CallSink      = types.CallSink
	CallEventSink = types.CallEventSink
	LegInfo       = types.LegInfo
	CallInfo      = types.CallInfo

	ExtensionRegistry = registry.ExtensionRegistry
	DeviceRegistry    = registry.DeviceRegistry
	ExtensionBinding  = registry.ExtensionBinding
	Registration      = registry.Registration
)

const (
	StateInitiated = types.StateInitiated
	StateRinging   = types.StateRinging
	StateAnswered  = types.StateAnswered
	StateBridged   = types.StateBridged
	StateEnding    = types.StateEnding
	StateEnded     = types.StateEnded

	LegNew      = types.LegNew
	LegRinging  = types.LegRinging
	LegAnswered = types.LegAnswered
	LegBridged  = types.LegBridged
	LegEnded    = types.LegEnded

	extensionReservationTTL = registry.ExtensionReservationTTL

	DefaultDomain = domain.DefaultDomain
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent

	NewExtensionRegistry = registry.NewExtensionRegistry
	NewDeviceRegistry    = registry.NewDeviceRegistry

	extensionPattern = types.ExtensionPattern
	domainPattern    = types.DomainPattern
	legIDPattern     = types.LegIDPattern
)
