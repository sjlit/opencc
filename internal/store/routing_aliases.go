package store

import "github.com/sjlit/opencc/internal/routing"

type (
	Device        = routing.Device
	TrunkMode     = routing.TrunkMode
	Trunk         = routing.Trunk
	OutboundRoute = routing.OutboundRoute
)

const (
	TrunkModePeer           = routing.TrunkModePeer
	TrunkModeRegister       = routing.TrunkModeRegister
	TrunkModeRemoteRegister = routing.TrunkModeRemoteRegister
)

var (
	ErrDeviceNotFound        = routing.ErrDeviceNotFound
	ErrDeviceExists          = routing.ErrDeviceExists
	ErrDeviceInUse           = routing.ErrDeviceInUse
	ErrTrunkNotFound         = routing.ErrTrunkNotFound
	ErrTrunkExists           = routing.ErrTrunkExists
	ErrTrunkInvalid          = routing.ErrTrunkInvalid
	ErrTrunkInUse            = routing.ErrTrunkInUse
	ErrOutboundRouteNotFound = routing.ErrOutboundRouteNotFound
	ErrOutboundRouteExists   = routing.ErrOutboundRouteExists
	ErrOutboundRouteInvalid  = routing.ErrOutboundRouteInvalid
)
