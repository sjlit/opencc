package monitor

import (
	"github.com/sjlit/opencc/internal/telephony/call"
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	Manager = call.Manager
	Call    = call.Call

	CallKey          = types.CallKey
	LegKey           = types.LegKey
	CallInfo         = types.CallInfo
	LegInfo          = types.LegInfo
	ExtensionBinding = registry.ExtensionBinding
	ExtensionKey     = registry.ExtensionKey
	Registration     = registry.Registration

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
)

var (
	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall

	ErrExtensionBusy = registry.ErrExtensionBusy

	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous
	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer

	NormalizeDomain = domain.NormalizeDomain
	NewDomainRouter = domain.NewDomainRouter
	NewExtensionKey = registry.NewExtensionKey

	extensionPattern = types.ExtensionPattern
	domainPattern    = types.DomainPattern
	legIDPattern     = types.LegIDPattern
)
