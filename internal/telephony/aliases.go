package telephony

import (
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/media"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

// Value types and shared errors are defined in the subpackages and re-exported
// here so existing callers keep using internal/telephony.
type (
	State         = types.State
	LegState      = types.LegState
	CallKey       = types.CallKey
	LegKey        = types.LegKey
	CallSink      = types.CallSink
	CallEventSink = types.CallEventSink
	LegInfo       = types.LegInfo
	CallInfo      = types.CallInfo

	DomainRoute  = domain.DomainRoute
	DomainRouter = domain.DomainRouter

	ExtensionState    = registry.ExtensionState
	ExtensionKey      = registry.ExtensionKey
	ExtensionCall     = registry.ExtensionCall
	Registration      = registry.Registration
	ExtensionInfo     = registry.ExtensionInfo
	ExtensionBinding  = registry.ExtensionBinding
	ExtensionRegistry = registry.ExtensionRegistry
	DeviceRegistry    = registry.DeviceRegistry

	AgentState          = registry.AgentState
	AgentStats          = registry.AgentStats
	AgentAssignmentInfo = registry.AgentAssignmentInfo
	AgentInfo           = registry.AgentInfo
	AgentAssignment     = registry.AgentAssignment
	AcquireRequest      = registry.AcquireRequest

	QueueMedia = media.QueueMedia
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

	extensionReservationTTL = registry.ExtensionReservationTTL
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall

	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer
	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous

	NormalizeDomain     = domain.NormalizeDomain
	DomainFromEvent     = domain.DomainFromEvent
	BaseDomainFromEvent = domain.BaseDomainFromEvent
	NewDomainRouter     = domain.NewDomainRouter

	ErrExtensionBusy    = registry.ErrExtensionBusy
	ErrAgentNotFound    = registry.ErrAgentNotFound
	ErrAgentNotLoggedIn = registry.ErrAgentNotLoggedIn
	ErrAgentPaused      = registry.ErrAgentPaused
	ErrAgentBusy        = registry.ErrAgentBusy
	ErrAgentCooldown    = registry.ErrAgentCooldown
	ErrAgentWrapUp      = registry.ErrAgentWrapUp

	NewExtensionRegistry = registry.NewExtensionRegistry
	NewDeviceRegistry    = registry.NewDeviceRegistry
	NewExtensionKey      = registry.NewExtensionKey
	NewQueueMedia        = media.NewQueueMedia
)
