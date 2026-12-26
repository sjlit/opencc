package telephony

import (
	"context"
	"log/slog"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony/control"
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/edge"
	"github.com/sjlit/opencc/internal/telephony/media"
	"github.com/sjlit/opencc/internal/telephony/monitor"
	"github.com/sjlit/opencc/internal/telephony/recording"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/runtime"
	"github.com/sjlit/opencc/internal/telephony/types"
)

// Value types and shared errors are defined in the subpackages and re-exported
// here so existing callers keep using internal/telephony.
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

	DomainRoute  = domain.DomainRoute
	DomainRouter = domain.DomainRouter

	DeviceState          = registry.DeviceState
	DeviceKey            = registry.DeviceKey
	DeviceCall           = registry.DeviceCall
	DeviceUser           = registry.DeviceUser
	Registration         = registry.Registration
	RegistrationSource   = registry.RegistrationSource
	RegistrationIdentity = registry.RegistrationEventIdentity
	RegistrationStore    = registry.RegistrationStore
	DeviceInfo           = registry.DeviceInfo
	DeviceBinding        = registry.DeviceBinding
	DeviceAPI            = runtime.DeviceAPI

	AcdState          = registry.AcdState
	AcdStats          = registry.AcdStats
	AcdAssignmentInfo = registry.AcdAssignmentInfo
	AgentView         = registry.AgentView
	AcdAssignment     = registry.AcdAssignment
	AcquireRequest    = registry.AcquireRequest
	IdleAgent         = registry.IdleAgent

	QueueMedia = media.QueueMedia

	EdgeConfig  = edge.Config
	EdgeHeaders = edge.HeaderNames

	Manager        = runtime.Manager
	ManagerOptions = runtime.ManagerOptions
	Call           = runtime.Call

	Service             = control.Service
	ServiceOptions      = control.ServiceOptions
	ConnectManager      = control.ConnectManager
	ConnectOption       = control.ConnectOption
	ConnectRequest      = control.ConnectRequest
	ConnectResult       = control.ConnectResult
	OriginateRequest    = control.OriginateRequest
	OriginateResult     = control.OriginateResult
	DeviceResult        = control.DeviceResult
	TransferRequest     = control.TransferRequest
	TransferResult      = control.TransferResult
	DTMFRequest         = control.DTMFRequest
	ConsultRequest      = control.ConsultRequest
	ConsultStartRequest = control.ConsultStartRequest
	ConsultView         = control.ConsultView
	ConsultState        = control.ConsultState
	ConsultMedia        = control.ConsultMedia
	ConsultManager      = control.ConsultManager
	ConsultOption       = control.ConsultOption
	CallService         = control.CallService
	DeviceService       = control.DeviceService

	RecordingManager = recording.Manager
	RecordingOptions = recording.Options
	RecordingMeta    = recording.RecordingMeta

	MonitorManager = monitor.MonitorManager
	MonitorOption  = monitor.MonitorOption
	MonitorRequest = monitor.MonitorRequest
	MonitorState   = monitor.MonitorState
	MonitorMode    = monitor.MonitorMode
	WhisperTarget  = monitor.WhisperTarget
)

const (
	DefaultDomain = domain.DefaultDomain

	// MaxConnectTimeout is the longest connect a caller may request.
	MaxConnectTimeout = control.MaxConnectTimeout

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

	RegistrationSourceFS   = registry.RegistrationSourceFS
	RegistrationSourceEdge = registry.RegistrationSourceEdge

	MonitorListen  = monitor.MonitorListen
	MonitorWhisper = monitor.MonitorWhisper
	MonitorBarge   = monitor.MonitorBarge

	WhisperTargetTarget = monitor.WhisperTargetTarget
	WhisperTargetPeer   = monitor.WhisperTargetPeer

	DTMFTargetPeer = control.DTMFTargetPeer
	DTMFTargetSelf = control.DTMFTargetSelf

	ConsultRinging    = control.ConsultRinging
	ConsultTalking    = control.ConsultTalking
	ConsultCompleting = control.ConsultCompleting
	ConsultCanceling  = control.ConsultCanceling
)

var (
	DomainPattern       = types.DomainPattern
	IsReservedVar       = control.IsReservedVar
	DeviceNumberPattern = types.DeviceNumberPattern
	CallerIDPattern     = types.CallerIDPattern
	CallerNamePattern   = types.CallerNamePattern

	ErrInvalidArgument    = types.ErrInvalidArgument
	ErrCallNotFound       = types.ErrCallNotFound
	ErrCallNotActive      = types.ErrCallNotActive
	ErrNodeUnavailable    = types.ErrNodeUnavailable
	ErrNoActiveCall       = types.ErrNoActiveCall
	ErrLegNotFound        = types.ErrLegNotFound
	ErrLegNotActive       = types.ErrLegNotActive
	ErrCallNotBridged     = types.ErrCallNotBridged
	ErrDeviceStateChanged = types.ErrDeviceStateChanged

	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer
	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous
	ErrCrossDomainTransfer = domain.ErrCrossDomainTransfer

	ErrDeviceBusy         = registry.ErrDeviceBusy
	ErrDeviceInUse        = registry.ErrDeviceInUse
	ErrUserBusy           = registry.ErrUserBusy
	ErrAgentNotFound      = registry.ErrAgentNotFound
	ErrAgentNotLoggedIn   = registry.ErrAgentNotLoggedIn
	ErrAgentPaused        = registry.ErrAgentPaused
	ErrAgentBusy          = registry.ErrAgentBusy
	ErrAgentCooldown      = registry.ErrAgentCooldown
	ErrAgentWrapUp        = registry.ErrAgentWrapUp
	ErrAgentNotInWrapUp   = registry.ErrAgentNotInWrapUp
	ErrAgentNotRegistered = registry.ErrAgentNotRegistered
	ErrAgentNodeMismatch  = registry.ErrAgentNodeMismatch
	ErrAgentDeviceMissing = registry.ErrAgentDeviceMissing

	ErrRegistrationStoreUnavailable = registry.ErrRegistrationStoreUnavailable
	ErrRegistrationSourceNotAllowed = registry.ErrRegistrationSourceNotAllowed

	ErrConnectUnavailable = control.ErrConnectUnavailable
	ErrConnectBusy        = control.ErrConnectBusy
	ErrConnectTimeout     = control.ErrConnectTimeout
	ErrConnectFailed      = control.ErrConnectFailed
	ErrConnectCanceled    = control.ErrConnectCanceled

	ErrConnectTargetNoAnswer = control.ErrConnectTargetNoAnswer
	ErrConnectTargetBusy     = control.ErrConnectTargetBusy

	ErrConsultUnavailable   = control.ErrConsultUnavailable
	ErrConsultAlreadyActive = control.ErrConsultAlreadyActive
	ErrConsultNotActive     = control.ErrConsultNotActive
	ErrConsultNotAnswered   = control.ErrConsultNotAnswered
	ErrConsultBusy          = control.ErrConsultBusy
	ErrConsultFailed        = control.ErrConsultFailed
	ErrReleaseUnsupported   = control.ErrReleaseUnsupported
	ErrReleaseLimit         = control.ErrReleaseLimit

	ErrMonitorUnavailable      = monitor.ErrMonitorUnavailable
	ErrMonitorNotFound         = monitor.ErrMonitorNotFound
	ErrMonitorNotActive        = monitor.ErrMonitorNotActive
	ErrMonitorAlreadyActive    = monitor.ErrMonitorAlreadyActive
	ErrMonitorTargetNotFound   = monitor.ErrMonitorTargetNotFound
	ErrMonitorTargetAmbiguous  = monitor.ErrMonitorTargetAmbiguous
	ErrMonitorTargetNotActive  = monitor.ErrMonitorTargetNotActive
	ErrMonitorTargetNotBridged = monitor.ErrMonitorTargetNotBridged
	ErrMonitorTargetHeld       = monitor.ErrMonitorTargetHeld
	ErrMonitorSupervisorBusy   = monitor.ErrMonitorSupervisorBusy
	ErrMonitorSupervisorTarget = monitor.ErrMonitorSupervisorTarget
	ErrMonitorCrossNode        = monitor.ErrMonitorCrossNode
	ErrMonitorDTMFDisabled     = monitor.ErrMonitorDTMFDisabled
)

func NormalizeDomain(raw string) string {
	return domain.NormalizeDomain(raw)
}

func DomainFromEvent(event *esl.Event, fallback string) string {
	return domain.DomainFromEvent(event, fallback)
}

func BaseDomainFromEvent(event *esl.Event, fallback string) string {
	return domain.BaseDomainFromEvent(event, fallback)
}

func NewDomainRouter(defaultDomain string, routes []DomainRoute, allNodes []string) *DomainRouter {
	return domain.NewDomainRouter(defaultDomain, routes, allNodes)
}

func NewDeviceKey(domain, number string) DeviceKey {
	return registry.NewDeviceKey(domain, number)
}

func NewQueueMedia(nodes *esl.NodeManager, logger *slog.Logger) *QueueMedia {
	return media.NewQueueMedia(nodes, logger)
}

func NewManager(ctx context.Context, logger *slog.Logger, opts ...ManagerOptions) *Manager {
	return runtime.NewManager(ctx, logger, opts...)
}

func NewService(calls *Manager, nodes *esl.NodeManager, logger *slog.Logger, opts ...ServiceOptions) *Service {
	return control.NewService(calls, nodes, logger, opts...)
}

func NewConnectManager(ctx context.Context, calls *Manager, nodes *esl.NodeManager, domains *DomainRouter, logger *slog.Logger, opts ...ConnectOption) *ConnectManager {
	return control.NewConnectManager(ctx, calls, nodes, domains, logger, opts...)
}

func NewConsultManager(calls *Manager, nodes *esl.NodeManager, connect *ConnectManager, logger *slog.Logger, opts ...ConsultOption) *ConsultManager {
	return control.NewConsultManager(calls, nodes, connect, logger, opts...)
}

func WithConsultMedia(media ConsultMedia, sound string) ConsultOption {
	return control.WithConsultMedia(media, sound)
}

func NewMonitorManager(calls *Manager, nodes *esl.NodeManager, domains *DomainRouter, logger *slog.Logger, opts ...MonitorOption) *MonitorManager {
	return monitor.NewMonitorManager(calls, nodes, domains, logger, opts...)
}

func NewRecordingManager(
	calls *Manager,
	nodes *esl.NodeManager,
	logger *slog.Logger,
	opts ...RecordingOptions,
) *RecordingManager {
	return recording.NewManager(calls, nodes, logger, opts...)
}

func WithConnectEdge(cfg EdgeConfig) ConnectOption {
	return control.WithConnectEdge(cfg)
}

func WithMonitorEdge(cfg EdgeConfig) MonitorOption {
	return monitor.WithMonitorEdge(cfg)
}

func WithMonitorStateChange(fn func(domain string)) MonitorOption {
	return monitor.WithMonitorStateChange(fn)
}
