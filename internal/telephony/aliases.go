package telephony

import (
	"context"
	"log/slog"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony/call"
	"github.com/sjlit/opencc/internal/telephony/control"
	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/edge"
	"github.com/sjlit/opencc/internal/telephony/media"
	"github.com/sjlit/opencc/internal/telephony/monitor"
	"github.com/sjlit/opencc/internal/telephony/recording"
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

	EdgeConfig  = edge.Config
	EdgeHeaders = edge.HeaderNames

	Manager        = call.Manager
	ManagerOptions = call.ManagerOptions
	Call           = call.Call

	Service          = control.Service
	ServiceOptions   = control.ServiceOptions
	ConnectManager   = control.ConnectManager
	ConnectOption    = control.ConnectOption
	ConnectRequest   = control.ConnectRequest
	ConnectResult    = control.ConnectResult
	OriginateRequest = control.OriginateRequest
	OriginateResult  = control.OriginateResult
	ExtensionResult  = control.ExtensionResult
	TransferRequest  = control.TransferRequest
	CallService      = control.CallService
	ExtensionService = control.ExtensionService

	RecordingManager = recording.Manager
	RecordingOptions = recording.Options

	MonitorManager = monitor.MonitorManager
	MonitorOption  = monitor.MonitorOption
	MonitorRequest = monitor.MonitorRequest
	MonitorState   = monitor.MonitorState
	MonitorMode    = monitor.MonitorMode
	WhisperTarget  = monitor.WhisperTarget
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

	MonitorListen  = monitor.MonitorListen
	MonitorWhisper = monitor.MonitorWhisper
	MonitorBarge   = monitor.MonitorBarge

	WhisperTargetTarget = monitor.WhisperTargetTarget
	WhisperTargetPeer   = monitor.WhisperTargetPeer
)

var (
	DomainPattern    = types.DomainPattern
	ExtensionPattern = types.ExtensionPattern

	ErrInvalidArgument = types.ErrInvalidArgument
	ErrCallNotFound    = types.ErrCallNotFound
	ErrCallNotActive   = types.ErrCallNotActive
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrNoActiveCall    = types.ErrNoActiveCall
	ErrInboxFull       = call.ErrInboxFull

	ErrCrossNodeTransfer   = domain.ErrCrossNodeTransfer
	ErrDomainNotConfigured = domain.ErrDomainNotConfigured
	ErrNodeAmbiguous       = domain.ErrNodeAmbiguous

	ErrExtensionBusy    = registry.ErrExtensionBusy
	ErrAgentNotFound    = registry.ErrAgentNotFound
	ErrAgentNotLoggedIn = registry.ErrAgentNotLoggedIn
	ErrAgentPaused      = registry.ErrAgentPaused
	ErrAgentBusy        = registry.ErrAgentBusy
	ErrAgentCooldown    = registry.ErrAgentCooldown
	ErrAgentWrapUp      = registry.ErrAgentWrapUp

	ErrConnectUnavailable = control.ErrConnectUnavailable
	ErrConnectBusy        = control.ErrConnectBusy
	ErrConnectTimeout     = control.ErrConnectTimeout
	ErrConnectFailed      = control.ErrConnectFailed
	ErrConnectCanceled    = control.ErrConnectCanceled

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

func NewExtensionRegistry() *ExtensionRegistry {
	return registry.NewExtensionRegistry()
}

func NewDeviceRegistry() *DeviceRegistry {
	return registry.NewDeviceRegistry()
}

func NewExtensionKey(domain, extension string) ExtensionKey {
	return registry.NewExtensionKey(domain, extension)
}

func NewQueueMedia(nodes *esl.NodeManager, logger *slog.Logger) *QueueMedia {
	return media.NewQueueMedia(nodes, logger)
}

func NewManager(ctx context.Context, logger *slog.Logger, opts ...ManagerOptions) *Manager {
	return call.NewManager(ctx, logger, opts...)
}

func NewService(calls *Manager, nodes *esl.NodeManager, logger *slog.Logger, opts ...ServiceOptions) *Service {
	return control.NewService(calls, nodes, logger, opts...)
}

func NewConnectManager(ctx context.Context, calls *Manager, nodes *esl.NodeManager, domains *DomainRouter, logger *slog.Logger, opts ...ConnectOption) *ConnectManager {
	return control.NewConnectManager(ctx, calls, nodes, domains, logger, opts...)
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
