package control

import (
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/runtime"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	Manager  = runtime.Manager
	Call     = runtime.Call
	CallKey  = types.CallKey
	LegKey   = types.LegKey
	CallInfo = types.CallInfo
	LegInfo  = types.LegInfo

	DeviceBinding = registry.DeviceBinding
	DeviceInfo    = registry.DeviceInfo
	DeviceCall    = registry.DeviceCall
	DeviceKey     = registry.DeviceKey
	DeviceUser    = registry.DeviceUser
	Registration  = registry.Registration
	AgentView     = registry.AgentView
	AcdState      = registry.AcdState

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
	ErrInvalidArgument    = types.ErrInvalidArgument
	ErrCallNotFound       = types.ErrCallNotFound
	ErrCallNotActive      = types.ErrCallNotActive
	ErrNodeUnavailable    = types.ErrNodeUnavailable
	ErrNoActiveCall       = types.ErrNoActiveCall
	ErrLegNotFound        = types.ErrLegNotFound
	ErrLegNotActive       = types.ErrLegNotActive
	ErrCallNotBridged     = types.ErrCallNotBridged
	ErrDeviceStateChanged = types.ErrDeviceStateChanged

	ErrDeviceBusy    = registry.ErrDeviceBusy
	ErrDeviceInUse   = registry.ErrDeviceInUse
	ErrUserBusy      = registry.ErrUserBusy
	ErrAgentNotFound = registry.ErrAgentNotFound

	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer
	ErrCrossDomainTransfer = domain.ErrCrossDomainTransfer
	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous

	DTMFDigitsPattern = types.DTMFDigitsPattern

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent
	NewDomainRouter     = domain.NewDomainRouter
	NewDeviceKey        = registry.NewDeviceKey
)
