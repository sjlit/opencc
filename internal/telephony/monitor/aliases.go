package monitor

import (
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/runtime"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type (
	Manager = runtime.Manager
	Call    = runtime.Call

	CallKey       = types.CallKey
	LegKey        = types.LegKey
	CallInfo      = types.CallInfo
	LegInfo       = types.LegInfo
	DeviceBinding = registry.DeviceBinding
	DeviceKey     = registry.DeviceKey
	Registration  = registry.Registration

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

	ErrDeviceBusy = registry.ErrDeviceBusy

	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous
	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer

	NormalizeDomain = domain.NormalizeDomain
	NewDomainRouter = domain.NewDomainRouter
	NewDeviceKey    = registry.NewDeviceKey

	deviceNumberPattern = types.DeviceNumberPattern
	domainPattern       = types.DomainPattern
	legIDPattern        = types.LegIDPattern
)
