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

	ExtensionBinding  = registry.ExtensionBinding
	ExtensionRegistry = registry.ExtensionRegistry
	DeviceRegistry    = registry.DeviceRegistry
	ExtensionInfo     = registry.ExtensionInfo
	ExtensionCall     = registry.ExtensionCall
	ExtensionKey      = registry.ExtensionKey
	Registration      = registry.Registration
	AgentInfo         = registry.AgentInfo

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

	ExtensionIdle     = registry.ExtensionIdle
	ExtensionReserved = registry.ExtensionReserved
	ExtensionRinging  = registry.ExtensionRinging
	ExtensionTalking  = registry.ExtensionTalking
	ExtensionHeld     = registry.ExtensionHeld

	AgentLoggedOut = registry.AgentLoggedOut
	AgentAvailable = registry.AgentAvailable
	AgentPaused    = registry.AgentPaused
	AgentWrapUp    = registry.AgentWrapUp
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall

	ErrExtensionBusy = registry.ErrExtensionBusy
	ErrAgentNotFound = registry.ErrAgentNotFound

	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer
	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent
	NewDomainRouter     = domain.NewDomainRouter
	NewExtensionKey     = registry.NewExtensionKey

	ErrInboxFull = call.ErrInboxFull
)
