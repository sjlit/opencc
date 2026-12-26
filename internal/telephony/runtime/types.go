package runtime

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

	DeviceKey            = registry.DeviceKey
	DeviceBinding        = registry.DeviceBinding
	DeviceInfo           = registry.DeviceInfo
	DeviceCall           = registry.DeviceCall
	DeviceUser           = registry.DeviceUser
	Registration         = registry.Registration
	RegistrationSource   = registry.RegistrationSource
	RegistrationIdentity = registry.RegistrationEventIdentity
	RegistrationStore    = registry.RegistrationStore
	AgentView            = registry.AgentView
	AcdState             = registry.AcdState
	AcdStats             = registry.AcdStats
	AcdAssignment        = registry.AcdAssignment
	AcdAssignmentInfo    = registry.AcdAssignmentInfo
	AcquireRequest       = registry.AcquireRequest
	UserKey              = registry.UserKey
	IdleAgent            = registry.IdleAgent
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

	DefaultDomain = domain.DefaultDomain

	DeviceIdle     = registry.DeviceIdle
	DeviceReserved = registry.DeviceReserved
	DeviceRinging  = registry.DeviceRinging
	DeviceTalking  = registry.DeviceTalking
	DeviceHeld     = registry.DeviceHeld

	AcdLoggedOut = registry.AcdStateLoggedOut
	AcdAvailable = registry.AcdStateAvailable
	AcdPaused    = registry.AcdStatePaused
	AcdWrapUp    = registry.AcdStateWrapUp

	RegistrationSourceFS   = registry.RegistrationSourceFS
	RegistrationSourceEdge = registry.RegistrationSourceEdge
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall
	ErrDeviceBusy      = registry.ErrDeviceBusy

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent
	NewDeviceKey        = registry.NewDeviceKey
)
