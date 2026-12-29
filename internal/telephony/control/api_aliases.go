package control

import "github.com/sjlit/opencc/internal/telephony/api"

type (
	OriginateRequest    = api.OriginateRequest
	OriginateResult     = api.OriginateResult
	DeviceResult        = api.DeviceResult
	TransferRequest     = api.TransferRequest
	TransferResult      = api.TransferResult
	DTMFRequest         = api.DTMFRequest
	ConsultState        = api.ConsultState
	ConsultRequest      = api.ConsultRequest
	ConsultStartRequest = api.ConsultStartRequest
	ConsultView         = api.ConsultView
	CallService         = api.CallService
	DeviceService       = api.DeviceService
)

const (
	DTMFTargetPeer    = api.DTMFTargetPeer
	DTMFTargetSelf    = api.DTMFTargetSelf
	ConsultRinging    = api.ConsultRinging
	ConsultTalking    = api.ConsultTalking
	ConsultCompleting = api.ConsultCompleting
	ConsultCanceling  = api.ConsultCanceling
)

var (
	ErrConnectUnavailable    = api.ErrConnectUnavailable
	ErrConnectBusy           = api.ErrConnectBusy
	ErrConnectTimeout        = api.ErrConnectTimeout
	ErrConnectFailed         = api.ErrConnectFailed
	ErrConnectCanceled       = api.ErrConnectCanceled
	ErrConnectTargetNoAnswer = api.ErrConnectTargetNoAnswer
	ErrConnectTargetBusy     = api.ErrConnectTargetBusy

	ErrConsultUnavailable   = api.ErrConsultUnavailable
	ErrConsultAlreadyActive = api.ErrConsultAlreadyActive
	ErrConsultNotActive     = api.ErrConsultNotActive
	ErrConsultNotAnswered   = api.ErrConsultNotAnswered
	ErrConsultBusy          = api.ErrConsultBusy
	ErrConsultFailed        = api.ErrConsultFailed

	ErrReleaseUnsupported = api.ErrReleaseUnsupported
	ErrReleaseLimit       = api.ErrReleaseLimit

	IsReservedVar = api.IsReservedVar
)
