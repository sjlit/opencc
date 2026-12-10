package control

import (
	"github.com/sjlit/opencc/internal/telephony/call"
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	Manager  = call.Manager
	Call     = call.Call
	CallKey  = types.CallKey
	LegKey   = types.LegKey
	CallInfo = types.CallInfo
	LegInfo  = types.LegInfo

	DeviceBinding  = registry.DeviceBinding
	DeviceRegistry = registry.DeviceRegistry
	DeviceInfo     = registry.DeviceInfo
	DeviceCall     = registry.DeviceCall
	DeviceKey      = registry.DeviceKey
	DeviceUser     = registry.DeviceUser
	Registration   = registry.Registration
	AgentView      = registry.AgentView
	AcdState       = registry.AcdState

	DomainRoute  = domain.DomainRoute
	DomainRouter = domain.DomainRouter
)

const (
	DefaultDomain = domain.DefaultDomain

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

	DeviceIdle     = registry.DeviceIdle
	DeviceReserved = registry.DeviceReserved
	DeviceRinging  = registry.DeviceRinging
	DeviceTalking  = registry.DeviceTalking
	DeviceHeld     = registry.DeviceHeld

	AcdLoggedOut = registry.AcdStateLoggedOut
	AcdAvailable = registry.AcdStateAvailable
	AcdPaused    = registry.AcdStatePaused
	AcdWrapUp    = registry.AcdStateWrapUp
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall

	ErrDeviceBusy    = registry.ErrDeviceBusy
	ErrDeviceInUse   = registry.ErrDeviceInUse
	ErrUserBusy      = registry.ErrUserBusy
	ErrAgentNotFound = registry.ErrAgentNotFound

	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer
	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent
	NewDomainRouter     = domain.NewDomainRouter
	NewDeviceKey        = registry.NewDeviceKey

	ErrInboxFull = call.ErrInboxFull
)
