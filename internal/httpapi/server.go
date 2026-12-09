package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

// QueueStore is the persistence surface used by the queue CRUD API. The
// concrete implementation is store.QueueRepository.
type QueueStore interface {
	LoadQueue(ctx context.Context, domain, name string) (*acd.QueueDefinition, error)
	ListQueues(ctx context.Context, domain string) ([]acd.QueueDefinition, error)
	CreateQueue(ctx context.Context, def acd.QueueDefinition) error
	UpdateQueue(ctx context.Context, def acd.QueueDefinition) error
	ReplaceMembers(ctx context.Context, domain, name string, members []acd.QueueMember, expectedVersion uint64) error
	DeleteQueue(ctx context.Context, domain, name string) error
}

type QueueReloader interface {
	ReloadQueue(ctx context.Context, domain, name string) error
}

type QueueStateProvider interface {
	QueueState(ctx context.Context, domain, name string) (acd.QueueState, error)
}

type DeviceStore interface {
	GetDevice(ctx context.Context, domain, extension string) (*store.Device, error)
	ListDevices(ctx context.Context, domain string) ([]store.Device, error)
	CreateDevice(ctx context.Context, device store.Device) error
	UpdateDevice(ctx context.Context, device store.Device) error
	DeleteDevice(ctx context.Context, domain, extension string) error
}

type CDRStore interface {
	ListCalls(ctx context.Context, filter store.CDRCallFilter) ([]store.CDRCall, int64, error)
	GetCall(ctx context.Context, domain, node, callUUID string) (*store.CDRCallDetail, error)
}

// FlowStore is the persistence surface used by the flow CRUD API.
type FlowStore interface {
	ListFlows(ctx context.Context, domain string) ([]store.FlowSummary, error)
	ListFlowVersions(ctx context.Context, domain, flowID string) ([]store.FlowVersionInfo, error)
	LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*store.FlowVersion, error)
	CreateFlow(ctx context.Context, domain string, flow ivr.Flow) (*store.FlowVersion, error)
	CreateFlowVersion(ctx context.Context, domain, flowID string, flow ivr.Flow) (*store.FlowVersion, error)
	SetFlowVersionEnabled(ctx context.Context, domain, flowID string, version int, enabled bool) error
}

type FlowCache interface {
	InvalidateFlow(domain, flowID string)
}

type InboundRouteStore interface {
	ListInboundRoutes(ctx context.Context, domain string) ([]store.InboundRoute, error)
	GetInboundRoute(ctx context.Context, domain, destination string) (*store.InboundRoute, error)
	CreateInboundRoute(ctx context.Context, route store.InboundRoute) error
	UpdateInboundRoute(ctx context.Context, route store.InboundRoute) error
	DeleteInboundRoute(ctx context.Context, domain, destination string) error
}

type TrunkStore interface {
	ListTrunks(ctx context.Context, domain string) ([]store.Trunk, error)
	GetTrunk(ctx context.Context, domain, name string) (*store.Trunk, error)
	CreateTrunk(ctx context.Context, trunk store.Trunk) error
	UpdateTrunk(ctx context.Context, trunk store.Trunk) error
	DeleteTrunk(ctx context.Context, domain, name string) error
}

type ConfigSnapshot interface {
	Reload(ctx context.Context) error
	Status() store.SnapshotStatus
}

type GatewayReloader interface {
	RequestGateway(profile string)
	RequestKillGateway(profile, gateway string)
}

type OutboundRouteStore interface {
	ListOutboundRoutes(ctx context.Context, domain string) ([]store.OutboundRoute, error)
	GetOutboundRoute(ctx context.Context, domain, name string) (*store.OutboundRoute, error)
	CreateOutboundRoute(ctx context.Context, route store.OutboundRoute) error
	UpdateOutboundRoute(ctx context.Context, route store.OutboundRoute) error
	DeleteOutboundRoute(ctx context.Context, domain, name string) error
}

// MonitorService is the supervisor eavesdrop control surface.
type MonitorService interface {
	Start(ctx context.Context, req telephony.MonitorRequest) (telephony.MonitorState, error)
	Stop(ctx context.Context, domain, id string) error
	SetMode(ctx context.Context, domain, id string, mode telephony.MonitorMode, whisperTo telephony.WhisperTarget) (telephony.MonitorState, error)
	Get(ctx context.Context, domain, id string) (telephony.MonitorState, error)
	List(ctx context.Context, domain string, all bool) []telephony.MonitorState
}

type Deps struct {
	Config          *config.Config
	Logger          *slog.Logger
	Nodes           *esl.NodeManager
	Calls           *telephony.Manager
	Service         telephony.CallService
	Extensions      telephony.ExtensionService
	Queues          QueueStore
	ACD             QueueReloader
	QueueStates     QueueStateProvider
	Devices         DeviceStore
	CDR             CDRStore
	Flows           FlowStore
	FlowCache       FlowCache
	InboundRoutes   InboundRouteStore
	Trunks          TrunkStore
	OutboundRoutes  OutboundRouteStore
	Monitors        MonitorService
	ConfigSnapshot  ConfigSnapshot
	GatewayReloader GatewayReloader
	FSXML           fsxml.Provider
	Store           *store.Store
}

type Server struct {
	cfg             *config.Config
	logger          *slog.Logger
	nodes           *esl.NodeManager
	calls           *telephony.Manager
	service         telephony.CallService
	extensions      telephony.ExtensionService
	queues          QueueStore
	acd             QueueReloader
	queueStates     QueueStateProvider
	devices         DeviceStore
	cdr             CDRStore
	flows           FlowStore
	flowCache       FlowCache
	inboundRoutes   InboundRouteStore
	trunks          TrunkStore
	outboundRoutes  OutboundRouteStore
	monitors        MonitorService
	configSnapshot  ConfigSnapshot
	gatewayReloader GatewayReloader
	fsxml           fsxml.Provider
	store           *store.Store
	handler         http.Handler
	startAt         time.Time
}

func New(deps Deps) *Server {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:             deps.Config,
		logger:          logger,
		nodes:           deps.Nodes,
		calls:           deps.Calls,
		service:         deps.Service,
		extensions:      deps.Extensions,
		queues:          deps.Queues,
		acd:             deps.ACD,
		queueStates:     deps.QueueStates,
		devices:         deps.Devices,
		cdr:             deps.CDR,
		flows:           deps.Flows,
		flowCache:       deps.FlowCache,
		inboundRoutes:   deps.InboundRoutes,
		trunks:          deps.Trunks,
		outboundRoutes:  deps.OutboundRoutes,
		monitors:        deps.Monitors,
		configSnapshot:  deps.ConfigSnapshot,
		gatewayReloader: deps.GatewayReloader,
		fsxml:           deps.FSXML,
		store:           deps.Store,
		startAt:         time.Now(),
	}
	s.handler = s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) routes() http.Handler {
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.handleHealth)
	root.HandleFunc("GET /readyz", s.handleReady)
	root.Handle("/fs/xml", fsxml.New(s.logger, s.fsxml, fsxml.Options{
		Enabled:      s.cfg.FSXML.Enabled,
		AllowAll:     s.cfg.FSXML.AllowAll,
		AllowedCIDRs: s.cfg.FSXML.AllowedCIDRs,
	}))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/version", s.handleVersion)
	api.HandleFunc("GET /api/v1/system/status", s.handleSystemStatus)
	api.HandleFunc("GET /api/v1/system/config/status", s.handleConfigStatus)
	api.HandleFunc("POST /api/v1/system/config/reload", s.handleConfigReload)
	if s.cfg.Debug.Enabled {
		api.HandleFunc("POST /api/v1/system/esl/api", s.handleESLAPI)
	}
	api.HandleFunc("GET /api/v1/domains/{domain}/devices", s.handleDevices)
	api.HandleFunc("POST /api/v1/domains/{domain}/devices", s.handleDeviceCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/devices/{extension}", s.handleDevice)
	api.HandleFunc("PUT /api/v1/domains/{domain}/devices/{extension}", s.handleDeviceUpdate)
	api.HandleFunc("DELETE /api/v1/domains/{domain}/devices/{extension}", s.handleDeviceDelete)
	api.HandleFunc("GET /api/v1/domains/{domain}/cdr/calls", s.handleCDRCalls)
	api.HandleFunc("GET /api/v1/domains/{domain}/cdr/calls/{call_uuid}", s.handleCDRCall)
	api.HandleFunc("GET /api/v1/domains/{domain}/trunks", s.handleTrunks)
	api.HandleFunc("POST /api/v1/domains/{domain}/trunks", s.handleTrunkCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/trunks/{name}", s.handleTrunk)
	api.HandleFunc("GET /api/v1/domains/{domain}/trunks/{name}/state", s.handleTrunkState)
	api.HandleFunc("PUT /api/v1/domains/{domain}/trunks/{name}", s.handleTrunkUpdate)
	api.HandleFunc("DELETE /api/v1/domains/{domain}/trunks/{name}", s.handleTrunkDelete)
	api.HandleFunc("GET /api/v1/domains/{domain}/outbound-routes", s.handleOutboundRoutes)
	api.HandleFunc("POST /api/v1/domains/{domain}/outbound-routes", s.handleOutboundRouteCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/outbound-routes/{name}", s.handleOutboundRoute)
	api.HandleFunc("PUT /api/v1/domains/{domain}/outbound-routes/{name}", s.handleOutboundRouteUpdate)
	api.HandleFunc("DELETE /api/v1/domains/{domain}/outbound-routes/{name}", s.handleOutboundRouteDelete)
	api.HandleFunc("GET /api/v1/domains/{domain}/inbound-routes", s.handleInboundRoutes)
	api.HandleFunc("POST /api/v1/domains/{domain}/inbound-routes", s.handleInboundRouteCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/inbound-routes/{destination}", s.handleInboundRoute)
	api.HandleFunc("PUT /api/v1/domains/{domain}/inbound-routes/{destination}", s.handleInboundRouteUpdate)
	api.HandleFunc("DELETE /api/v1/domains/{domain}/inbound-routes/{destination}", s.handleInboundRouteDelete)
	api.HandleFunc("GET /api/v1/domains/{domain}/flows", s.handleFlows)
	api.HandleFunc("POST /api/v1/domains/{domain}/flows", s.handleFlowCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/flows/{flow_id}", s.handleFlow)
	api.HandleFunc("GET /api/v1/domains/{domain}/flows/{flow_id}/versions", s.handleFlowVersions)
	api.HandleFunc("GET /api/v1/domains/{domain}/flows/{flow_id}/versions/{version}", s.handleFlowVersion)
	api.HandleFunc("POST /api/v1/domains/{domain}/flows/{flow_id}/versions", s.handleFlowVersionCreate)
	api.HandleFunc("PUT /api/v1/domains/{domain}/flows/{flow_id}/versions/{version}/enabled", s.handleFlowVersionEnabled)
	api.HandleFunc("DELETE /api/v1/domains/{domain}/flows/{flow_id}/versions/{version}", s.handleFlowVersionDelete)
	api.HandleFunc("POST /api/v1/domains/{domain}/flows/{flow_id}/reload", s.handleFlowReload)
	api.HandleFunc("GET /api/v1/domains/{domain}/queues", s.handleQueues)
	api.HandleFunc("POST /api/v1/domains/{domain}/queues", s.handleQueueCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/queues/{name}", s.handleQueue)
	api.HandleFunc("GET /api/v1/domains/{domain}/queues/{name}/state", s.handleQueueState)
	api.HandleFunc("PUT /api/v1/domains/{domain}/queues/{name}", s.handleQueueUpdate)
	api.HandleFunc("DELETE /api/v1/domains/{domain}/queues/{name}", s.handleQueueDelete)
	api.HandleFunc("PUT /api/v1/domains/{domain}/queues/{name}/members", s.handleQueueMembers)
	api.HandleFunc("GET /api/v1/domains/{domain}/monitors", s.handleMonitors)
	api.HandleFunc("POST /api/v1/domains/{domain}/monitors", s.handleMonitorCreate)
	api.HandleFunc("GET /api/v1/domains/{domain}/monitors/{id}", s.handleMonitor)
	api.HandleFunc("POST /api/v1/domains/{domain}/monitors/{id}/stop", s.handleMonitorStop)
	api.HandleFunc("PUT /api/v1/domains/{domain}/monitors/{id}/mode", s.handleMonitorMode)
	api.HandleFunc("GET /api/v1/domains/{domain}/calls", s.handleCalls)
	api.HandleFunc("GET /api/v1/domains/{domain}/calls/{id}", s.handleCall)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls", s.handleOriginate)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls/{id}/hangup", s.handleHangup)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls/{id}/transfer", s.handleTransfer)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls/{id}/hold", s.handleHold)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls/{id}/unhold", s.handleUnhold)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls/{id}/mute", s.handleMute)
	api.HandleFunc("POST /api/v1/domains/{domain}/calls/{id}/unmute", s.handleUnmute)
	api.HandleFunc("GET /api/v1/domains/{domain}/extensions/{ext}", s.handleExtension)
	api.HandleFunc("GET /api/v1/domains/{domain}/agents", s.handleAgents)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/agent/login", s.handleExtensionAgentLogin)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/agent/logout", s.handleExtensionAgentLogout)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/agent/pause", s.handleExtensionAgentPause)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/agent/resume", s.handleExtensionAgentResume)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/answer", s.handleExtensionAnswer)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/hangup", s.handleExtensionHangup)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/transfer", s.handleExtensionTransfer)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/hold", s.handleExtensionHold)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/unhold", s.handleExtensionUnhold)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/mute", s.handleExtensionMute)
	api.HandleFunc("POST /api/v1/domains/{domain}/extensions/{ext}/unmute", s.handleExtensionUnmute)
	root.Handle("/api/v1/", auth.APIKey(s.cfg.Auth.APIKey, api))

	return s.middleware(root)
}
