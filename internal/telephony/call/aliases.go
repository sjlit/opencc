package call

import (
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	State                = types.State
	LegState             = types.LegState
	CallKey              = types.CallKey
	LegKey               = types.LegKey
	CallSink             = types.CallSink
	CallEventSink        = types.CallEventSink
	CallClosedReasonSink = types.CallClosedReasonSink
	LegInfo              = types.LegInfo
	CallInfo             = types.CallInfo

	DeviceRegistry = registry.DeviceRegistry
	DeviceBinding  = registry.DeviceBinding
	Registration   = registry.Registration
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

	deviceReservationTTL = registry.DeviceReservationTTL

	DefaultDomain = domain.DefaultDomain
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrDeviceBusy      = registry.ErrDeviceBusy
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent

	NewDeviceRegistry = registry.NewDeviceRegistry

	deviceNumberPattern = types.DeviceNumberPattern
	domainPattern       = types.DomainPattern
	legIDPattern        = types.LegIDPattern
)
