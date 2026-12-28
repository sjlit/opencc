// Package routing contains the pure device, trunk and outbound-route models
// shared by the persistence layer, provisioning workflows and XML adapters.
package routing

import (
	"errors"
	"time"
)

var (
	ErrDeviceNotFound        = errors.New("device not found")
	ErrDeviceExists          = errors.New("device already exists")
	ErrDeviceInUse           = errors.New("device is in use")
	ErrTrunkNotFound         = errors.New("trunk not found")
	ErrTrunkExists           = errors.New("trunk already exists")
	ErrTrunkInvalid          = errors.New("trunk is invalid")
	ErrTrunkInUse            = errors.New("trunk is referenced by an outbound route")
	ErrOutboundRouteNotFound = errors.New("outbound route not found")
	ErrOutboundRouteExists   = errors.New("outbound route already exists")
	ErrOutboundRouteInvalid  = errors.New("outbound route is invalid")
	ErrInboundRouteNotFound  = errors.New("inbound route not found")
	ErrInboundRouteExists    = errors.New("inbound route already exists")
	// ErrDirectoryUserExists is returned when a device number and a
	// remote-register trunk username collide in the same domain.
	ErrDirectoryUserExists = errors.New("directory user already exists")
)

// Device is the persisted directory configuration for one device number.
// Runtime registration/ACD state lives in the telephony Runtime, not here.
type Device struct {
	Domain         string
	Number         string
	DisplayName    string
	Password       string
	CallTimeout    int
	UserContext    string
	CallerIDName   string
	CallerIDNumber string
	Enabled        bool
	Revision       uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type TrunkMode string

const (
	TrunkModePeer           TrunkMode = "peer"
	TrunkModeRegister       TrunkMode = "register"
	TrunkModeRemoteRegister TrunkMode = "remote_register"
)

// Trunk is one outbound SIP line. Mode determines which fields are active:
//
//	peer            proxy + gateway, no registration
//	register        proxy + gateway with SIP registration
//	remote-register external gateway registers to FreeSWITCH
type Trunk struct {
	Domain           string
	Name             string
	TrunkMode        TrunkMode
	Profile          string
	GatewayName      string
	Proxy            string
	Transport        string
	Username         string
	Password         string
	FromDomain       string
	FromUser         string
	RegisterUser     string
	RegisterPassword string
	CallerIDName     string
	CallerIDNumber   string
	ExpireSeconds    int
	RetrySeconds     int
	CodecPrefs       string
	Enabled          bool
	Revision         uint64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type OutboundRoute struct {
	Domain         string
	Name           string
	Priority       int
	MatchPrefix    string
	StripDigits    int
	Prepend        string
	TrunkName      string
	CallerIDMode   string
	CallerIDNumber string
	Enabled        bool
	Revision       uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type InboundRoute struct {
	Domain      string
	Destination string
	FlowID      string
	FlowVersion int
	Enabled     bool
	Revision    uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type DeviceListFilter struct {
	Domain  string
	Query   string
	Enabled *bool
	Limit   int
	Offset  int
}

type TrunkListFilter struct {
	Domain    string
	Query     string
	TrunkMode string
	Enabled   *bool
	Limit     int
	Offset    int
}

type OutboundRouteListFilter struct {
	Domain    string
	Query     string
	TrunkName string
	Enabled   *bool
	Limit     int
	Offset    int
}

type InboundRouteListFilter struct {
	Domain  string
	Query   string
	FlowID  string
	Enabled *bool
	Limit   int
	Offset  int
}
