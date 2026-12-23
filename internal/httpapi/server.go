package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/push"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

// QueueStore is the persistence surface used by the queue CRUD API. The
// concrete implementation is store.QueueRepository.
type QueueStore interface {
	LoadQueue(ctx context.Context, domain, name string) (*acd.QueueDefinition, error)
	ListQueues(ctx context.Context, domain string) ([]acd.QueueDefinition, error)
	ListQueuesPage(ctx context.Context, filter store.QueueListFilter) ([]acd.QueueDefinition, int64, error)
	CreateQueue(ctx context.Context, def acd.QueueDefinition) error
	UpdateQueue(ctx context.Context, def acd.QueueDefinition) error
	ReplaceMembers(ctx context.Context, domain, name string, members []acd.QueueMember, expectedVersion uint64) error
	DeleteQueue(ctx context.Context, domain, name string) error
}

type QueueStateProvider interface {
	QueueState(ctx context.Context, domain, name string) (acd.QueueState, error)
}

// QueueWaitingProvider exposes the current queued callers for one domain. It
// backs the REST fallback used by the console when the event stream is down.
type QueueWaitingProvider interface {
	WaitingCalls(ctx context.Context, domain string) ([]acd.WaitingCall, error)
}

type DeviceStore interface {
	GetDevice(ctx context.Context, domain, number string) (*store.Device, error)
	ListDevices(ctx context.Context, domain string) ([]store.Device, error)
	ListDevicesPage(ctx context.Context, filter store.DeviceListFilter) ([]store.Device, int64, error)
	CreateDevice(ctx context.Context, device store.Device) error
	UpdateDevice(ctx context.Context, device store.Device) error
	DeleteDevice(ctx context.Context, domain, number string) error
}

type CDRStore interface {
	ListCalls(ctx context.Context, filter store.CDRCallFilter) ([]store.CDRCall, int64, error)
	GetCall(ctx context.Context, domain, node, callID string) (*store.CDRCallDetail, error)
	ListQueueAttempts(
		ctx context.Context,
		filter store.CDRQueueAttemptFilter,
	) ([]store.CDRQueueAttempt, int64, error)
}

// FlowStore is the persistence surface used by the flow CRUD API.
type FlowStore interface {
	ListFlows(ctx context.Context, domain string) ([]store.FlowSummary, error)
	ListFlowsPage(ctx context.Context, filter store.FlowListFilter) ([]store.FlowSummary, int64, error)
	ListFlowVersions(ctx context.Context, domain, flowID string) ([]store.FlowVersionInfo, error)
	ListFlowVersionsPage(ctx context.Context, domain, flowID string, limit, offset int) ([]store.FlowVersionInfo, int64, error)
	LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*store.FlowVersion, error)
	CreateFlow(ctx context.Context, domain string, flow ivr.FlowDef) (*store.FlowVersion, error)
	CreateFlowVersion(ctx context.Context, domain, flowID string, flow ivr.FlowDef) (*store.FlowVersion, error)
	PublishFlowVersion(ctx context.Context, domain, flowID string, version int) error
}

type InboundRouteStore interface {
	ListInboundRoutes(ctx context.Context, domain string) ([]store.InboundRoute, error)
	ListInboundRoutesPage(ctx context.Context, filter store.InboundRouteListFilter) ([]store.InboundRoute, int64, error)
	GetInboundRoute(ctx context.Context, domain, destination string) (*store.InboundRoute, error)
	CreateInboundRoute(ctx context.Context, route store.InboundRoute) error
	UpdateInboundRoute(ctx context.Context, route store.InboundRoute) error
	DeleteInboundRoute(ctx context.Context, domain, destination string) error
}

type TrunkStore interface {
	ListTrunks(ctx context.Context, domain string) ([]store.Trunk, error)
	ListTrunksPage(ctx context.Context, filter store.TrunkListFilter) ([]store.Trunk, int64, error)
	GetTrunk(ctx context.Context, domain, name string) (*store.Trunk, error)
	CreateTrunk(ctx context.Context, trunk store.Trunk) error
	UpdateTrunk(ctx context.Context, trunk store.Trunk) error
	DeleteTrunk(ctx context.Context, domain, name string) error
}

type ConfigController interface {
	Current() *store.ConfigSnapshot
	Notify()
	Status() store.ConfigStatus
}

type OutboundRouteStore interface {
	ListOutboundRoutes(ctx context.Context, domain string) ([]store.OutboundRoute, error)
	ListOutboundRoutesPage(ctx context.Context, filter store.OutboundRouteListFilter) ([]store.OutboundRoute, int64, error)
	GetOutboundRoute(ctx context.Context, domain, name string) (*store.OutboundRoute, error)
	CreateOutboundRoute(ctx context.Context, route store.OutboundRoute) error
	UpdateOutboundRoute(ctx context.Context, route store.OutboundRoute) error
	DeleteOutboundRoute(ctx context.Context, domain, name string) error
}

// UserStore is the persistence surface used by the user management API.
type UserStore interface {
	GetUserByID(ctx context.Context, id uint64) (*store.User, error)
	GetUserByUsername(ctx context.Context, username string) (*store.User, error)
	GetUserByPrimaryDeviceNumber(ctx context.Context, domain, number string) (*store.User, error)
	ListUsers(ctx context.Context, domain string) ([]store.User, error)
	ListUsersPage(ctx context.Context, filter store.UserListFilter) ([]store.User, int64, error)
	CreateUser(ctx context.Context, user store.User) error
	UpdateUser(ctx context.Context, user store.User) error
	DeleteUser(ctx context.Context, id uint64) error
}

// AuditStore persists and queries API audit records.
type AuditStore interface {
	Write(ctx context.Context, entry store.AuditLog) error
	List(ctx context.Context, filter store.AuditLogFilter) ([]store.AuditLog, int64, error)
}

// MonitorService is the supervisor eavesdrop control surface.
type MonitorService interface {
	Start(ctx context.Context, req telephony.MonitorRequest) (telephony.MonitorState, error)
	Stop(ctx context.Context, domain, id string) error
	SetMode(ctx context.Context, domain, id string, mode telephony.MonitorMode, whisperTo telephony.WhisperTarget) (telephony.MonitorState, error)
	Get(ctx context.Context, domain, id string) (telephony.MonitorState, error)
	List(ctx context.Context, domain string, all bool) []telephony.MonitorState
}

// RecordingStore is the recording metadata surface used by playback handlers.
type RecordingStore interface {
	GetRecording(ctx context.Context, domain, recordingID string) (*store.Recording, error)
	MarkRecordingMissing(ctx context.Context, domain, recordingID string) error
}

// RetentionStatusProvider exposes configured retention job status.
type RetentionStatusProvider interface {
	Status() []retention.Status
}

// ReportService computes call-center reports.
type ReportService interface {
	Calls(ctx context.Context, q reports.Query) (reports.CallReport, error)
	Queues(ctx context.Context, q reports.Query) (reports.QueueReport, error)
	Agents(ctx context.Context, q reports.Query) (reports.AgentReport, error)
	Timeline(ctx context.Context, domain string, userID uint64, from, to time.Time, loc *time.Location) (reports.TimelineReport, error)
}

// AuthService is the authentication surface used by HTTP handlers.
type AuthService interface {
	Middleware(http.Handler) http.Handler
	Login(ctx context.Context, username, password string, meta auth.SessionMeta) (*store.User, auth.TokenPair, error)
	Refresh(ctx context.Context, refreshToken string) (*store.User, auth.TokenPair, error)
	Authenticate(ctx context.Context, rawToken string) (auth.Principal, error)
	Logout(ctx context.Context, sessionID string) error
	ChangePassword(ctx context.Context, userID uint64, currentSessionID, oldPassword, newPassword string) error
	RevokeUserSessions(ctx context.Context, userID uint64, exceptSessionID string) error
}

// DirectoryNotifier receives non-blocking user-directory change notifications
// so realtime agent state can refresh without polling the database.
type DirectoryNotifier interface {
	NotifyUserDirectoryChanged(domain string)
}

type Deps struct {
	Config            *config.Config
	Logger            *slog.Logger
	Nodes             *esl.NodeManager
	Calls             *telephony.Manager
	Service           telephony.CallService
	DeviceControl     telephony.DeviceService
	Queues            QueueStore
	QueueStates       QueueStateProvider
	QueueWaiting      QueueWaitingProvider
	Devices           DeviceStore
	CDR               CDRStore
	Flows             FlowStore
	FlowRuns          FlowRunStore
	InboundRoutes     InboundRouteStore
	Trunks            TrunkStore
	OutboundRoutes    OutboundRouteStore
	Monitors          MonitorService
	ConfigController  ConfigController
	FSXML             fsxml.Provider
	Store             *store.Store
	Auth              AuthService
	Users             UserStore
	Audit             AuditStore
	Push              *push.Hub
	Tickets           *push.TicketStore
	Console           fs.FS
	Recordings        RecordingStore
	Retention         RetentionStatusProvider
	ReportService     ReportService
	DirectoryNotifier DirectoryNotifier
	// NodeReady reports whether all configured FreeSWITCH nodes completed
	// clean-slate recovery. Nil means readiness only checks connectivity.
	NodeReady func() bool
	// NodeState reports the recovery state of one node for status output.
	NodeState func(node string) string
}

type Server struct {
	cfg                *config.Config
	logger             *slog.Logger
	nodes              *esl.NodeManager
	calls              *telephony.Manager
	service            telephony.CallService
	deviceControl      telephony.DeviceService
	queues             QueueStore
	queueStates        QueueStateProvider
	queueWaiting       QueueWaitingProvider
	devices            DeviceStore
	cdr                CDRStore
	flows              FlowStore
	flowRuns           FlowRunStore
	inboundRoutes      InboundRouteStore
	trunks             TrunkStore
	outboundRoutes     OutboundRouteStore
	monitors           MonitorService
	configController   ConfigController
	fsxml              fsxml.Provider
	store              *store.Store
	authService        AuthService
	users              UserStore
	audit              AuditStore
	push               *push.Hub
	tickets            *push.TicketStore
	console            fs.FS
	recordings         RecordingStore
	retention          RetentionStatusProvider
	reportService      ReportService
	directoryNotifier  DirectoryNotifier
	nodeReady          func() bool
	nodeState          func(node string) string
	recordingTickets   *recordingTicketStore
	auditCh            chan store.AuditLog
	auditStop          chan struct{}
	auditDone          chan struct{}
	auditCloseOnce     sync.Once
	durationHistograms sync.Map
	loginLimiter       *rateLimiter
	reportSem          chan struct{}
	trustedProxies     []*net.IPNet
	edgeToken          string
	edgeAllowedCIDRs   []*net.IPNet
	handler            http.Handler
	startAt            time.Time
}

func New(deps Deps) *Server {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:               deps.Config,
		logger:            logger,
		nodes:             deps.Nodes,
		calls:             deps.Calls,
		service:           deps.Service,
		deviceControl:     deps.DeviceControl,
		queues:            deps.Queues,
		queueStates:       deps.QueueStates,
		queueWaiting:      deps.QueueWaiting,
		devices:           deps.Devices,
		cdr:               deps.CDR,
		flows:             deps.Flows,
		flowRuns:          deps.FlowRuns,
		inboundRoutes:     deps.InboundRoutes,
		trunks:            deps.Trunks,
		outboundRoutes:    deps.OutboundRoutes,
		monitors:          deps.Monitors,
		configController:  deps.ConfigController,
		fsxml:             deps.FSXML,
		store:             deps.Store,
		authService:       deps.Auth,
		users:             deps.Users,
		audit:             deps.Audit,
		push:              deps.Push,
		tickets:           deps.Tickets,
		console:           deps.Console,
		recordings:        deps.Recordings,
		retention:         deps.Retention,
		reportService:     deps.ReportService,
		directoryNotifier: deps.DirectoryNotifier,
		nodeReady:         deps.NodeReady,
		nodeState:         deps.NodeState,
		recordingTickets:  newRecordingTicketStore(),
		loginLimiter:      newRateLimiter(),
		reportSem:         make(chan struct{}, 4),
		startAt:           time.Now(),
	}
	if s.cfg != nil {
		s.trustedProxies = parseTrustedProxies(s.cfg.HTTP.TrustedProxies)
		s.edgeToken = s.cfg.Telephony.Edge.PushToken
		s.edgeAllowedCIDRs = parseTrustedProxies(s.cfg.Telephony.Edge.AllowedCIDRs)
	}
	s.handler = s.routes()
	if s.audit != nil {
		s.auditCh = make(chan store.AuditLog, 1024)
		s.auditStop = make(chan struct{})
		s.auditDone = make(chan struct{})
		go s.runAuditWriter()
	}
	return s
}

// Close drains the asynchronous audit queue. It must be called after the HTTP
// server stops accepting requests and before the database is closed.
func (s *Server) Close(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.auditCloseOnce.Do(func() {
		if s.auditStop == nil {
			return
		}
		close(s.auditStop)
	})
	if s.auditDone == nil {
		return
	}
	select {
	case <-s.auditDone:
	case <-ctx.Done():
		s.logger.Warn("audit writer drain timed out")
	}
}

func (s *Server) runAuditWriter() {
	defer close(s.auditDone)
	for {
		select {
		case entry := <-s.auditCh:
			s.writeAudit(entry)
		case <-s.auditStop:
			// Drain what is already queued, but never let shutdown hang on a
			// database outage.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case entry := <-s.auditCh:
					s.writeAudit(entry)
				default:
					return
				}
			}
			dropped := 0
			for draining := true; draining; {
				select {
				case <-s.auditCh:
					dropped++
				default:
					draining = false
				}
			}
			if dropped > 0 {
				metrics.Counter("audit_dropped_total", map[string]string{"reason": "shutdown_timeout"}).Add(uint64(dropped))
			}
			s.logger.Warn("audit writer drain budget exhausted", "dropped", dropped)
			return
		}
	}
}

func (s *Server) writeAudit(entry store.AuditLog) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.audit.Write(ctx, entry); err != nil {
		metrics.Counter("audit_write_failures_total", nil).Add(1)
		s.logger.Error("audit log write failed",
			"request_id", entry.RequestID,
			"method", entry.Method,
			"path", entry.Path,
			"error", err,
		)
	}
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) routes() http.Handler {
	public := http.NewServeMux()
	public.HandleFunc("GET /healthz", s.handleHealth)
	public.HandleFunc("GET /readyz", s.handleReady)
	public.Handle("GET /metrics", s.metricsHandler())
	public.Handle("/fs/xml", fsxml.New(s.logger, s.fsxml, fsxml.Options{
		Enabled:      s.cfg.FSXML.Enabled,
		AllowAll:     s.cfg.FSXML.AllowAll,
		AllowedCIDRs: s.cfg.FSXML.AllowedCIDRs,
		DialplanGate: s.nodeReady,
	}))
	public.Handle("POST /internal/sip/registrations", s.edgeAuth(http.HandlerFunc(s.handleEdgeRegistration)))
	if s.console != nil {
		public.Handle("GET /console/", consoleHandler(s.console))
		public.HandleFunc("GET /console", redirectToConsole)
		public.HandleFunc("GET /{$}", redirectToConsole)
	}

	api := http.NewServeMux()
	admin := s.requireRoles(store.UserRoleAdmin)
	supervisor := s.requireRoles(store.UserRoleAdmin, store.UserRoleSupervisor)

	api.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	api.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)
	api.HandleFunc("POST /api/v1/auth/console/login", s.handleConsoleLogin)
	api.HandleFunc("POST /api/v1/auth/console/refresh", s.handleConsoleRefresh)
	api.HandleFunc("POST /api/v1/auth/console/logout", s.handleConsoleLogout)
	api.HandleFunc("GET /api/v1/auth/me", s.handleMe)
	api.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	api.HandleFunc("POST /api/v1/auth/password", s.handlePasswordChange)
	api.HandleFunc("GET /api/v1/version", s.handleVersion)
	api.HandleFunc("GET /api/v1/query-policies", s.handleQueryPolicies)

	api.HandleFunc("GET /api/v1/system/status", admin(s.handleSystemStatus))
	api.HandleFunc("GET /api/v1/system/nodes", supervisor(s.handleSystemNodes))
	api.HandleFunc("GET /api/v1/system/config/status", admin(s.handleConfigStatus))
	api.HandleFunc("POST /api/v1/system/config/reload", admin(s.handleConfigReload))
	api.HandleFunc("GET /api/v1/system/retention/status", admin(s.handleRetentionStatus))
	api.HandleFunc("POST /api/v1/events/tickets", s.handleEventTicket)
	api.HandleFunc("GET /api/v1/events/ws", s.handleEventWS)
	if s.cfg.Debug.Enabled {
		api.HandleFunc("POST /api/v1/system/esl/api", admin(s.handleESLAPI))
	}

	// User management and audit queries perform their own admin check.
	api.HandleFunc("GET /api/v1/users", s.handleUsers)
	api.HandleFunc("POST /api/v1/users", s.handleUserCreate)
	api.HandleFunc("GET /api/v1/users/options", s.handleUserOptions)
	api.HandleFunc("GET /api/v1/users/{id}", s.handleUser)
	api.HandleFunc("PUT /api/v1/users/{id}", s.handleUserUpdate)
	api.HandleFunc("DELETE /api/v1/users/{id}", s.handleUserDelete)
	api.HandleFunc("GET /api/v1/audit-logs", s.handleAuditLogs)

	// Configuration is administrator-only.
	api.HandleFunc("GET /api/v1/devices", supervisor(s.handleDevices))
	api.HandleFunc("POST /api/v1/devices", admin(s.handleDeviceCreate))
	api.HandleFunc("GET /api/v1/devices/options", supervisor(s.handleDeviceOptions))
	api.HandleFunc("GET /api/v1/devices/{number}", supervisor(s.handleDevice))
	api.HandleFunc("PUT /api/v1/devices/{number}", admin(s.handleDeviceUpdate))
	api.HandleFunc("DELETE /api/v1/devices/{number}", admin(s.handleDeviceDelete))
	api.HandleFunc("GET /api/v1/trunks", admin(s.handleTrunks))
	api.HandleFunc("POST /api/v1/trunks", admin(s.handleTrunkCreate))
	api.HandleFunc("GET /api/v1/trunks/options", admin(s.handleTrunkOptions))
	api.HandleFunc("GET /api/v1/trunks/{name}", admin(s.handleTrunk))
	api.HandleFunc("GET /api/v1/trunks/{name}/state", admin(s.handleTrunkState))
	api.HandleFunc("PUT /api/v1/trunks/{name}", admin(s.handleTrunkUpdate))
	api.HandleFunc("DELETE /api/v1/trunks/{name}", admin(s.handleTrunkDelete))
	api.HandleFunc("GET /api/v1/outbound-routes", admin(s.handleOutboundRoutes))
	api.HandleFunc("POST /api/v1/outbound-routes", admin(s.handleOutboundRouteCreate))
	api.HandleFunc("GET /api/v1/outbound-routes/{name}", admin(s.handleOutboundRoute))
	api.HandleFunc("PUT /api/v1/outbound-routes/{name}", admin(s.handleOutboundRouteUpdate))
	api.HandleFunc("DELETE /api/v1/outbound-routes/{name}", admin(s.handleOutboundRouteDelete))
	api.HandleFunc("GET /api/v1/inbound-routes", admin(s.handleInboundRoutes))
	api.HandleFunc("POST /api/v1/inbound-routes", admin(s.handleInboundRouteCreate))
	api.HandleFunc("GET /api/v1/inbound-routes/{destination}", admin(s.handleInboundRoute))
	api.HandleFunc("PUT /api/v1/inbound-routes/{destination}", admin(s.handleInboundRouteUpdate))
	api.HandleFunc("DELETE /api/v1/inbound-routes/{destination}", admin(s.handleInboundRouteDelete))
	api.HandleFunc("GET /api/v1/flow-kinds", admin(s.handleFlowKinds))
	api.HandleFunc("GET /api/v1/flows", admin(s.handleFlows))
	api.HandleFunc("POST /api/v1/flows", admin(s.handleFlowCreate))
	api.HandleFunc("GET /api/v1/flows/options", admin(s.handleFlowOptions))
	api.HandleFunc("GET /api/v1/flows/{flow_id}", admin(s.handleFlow))
	api.HandleFunc("GET /api/v1/flows/{flow_id}/versions", admin(s.handleFlowVersions))
	api.HandleFunc("GET /api/v1/flows/{flow_id}/versions/options", admin(s.handleFlowVersionOptions))
	api.HandleFunc("GET /api/v1/flows/{flow_id}/versions/{version}", admin(s.handleFlowVersion))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/versions", admin(s.handleFlowVersionCreate))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/publish", admin(s.handleFlowPublish))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/rollback", admin(s.handleFlowPublish))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/validate", admin(s.handleFlowValidate))
	api.HandleFunc("GET /api/v1/flow-runs", supervisor(s.handleFlowRuns))
	api.HandleFunc("GET /api/v1/flow-runs/stats", supervisor(s.handleFlowRunStats))
	api.HandleFunc("GET /api/v1/flow-runs/{run_id}", supervisor(s.handleFlowRun))
	api.HandleFunc("POST /api/v1/queues", admin(s.handleQueueCreate))
	api.HandleFunc("PUT /api/v1/queues/{name}", admin(s.handleQueueUpdate))
	api.HandleFunc("DELETE /api/v1/queues/{name}", admin(s.handleQueueDelete))
	api.HandleFunc("PUT /api/v1/queues/{name}/members", admin(s.handleQueueMembers))

	// Operational reads and call/monitor control are available to supervisors.
	api.HandleFunc("GET /api/v1/cdr/calls", supervisor(s.handleCDRCalls))
	api.HandleFunc("GET /api/v1/cdr/calls/{call_id}", supervisor(s.handleCDRCall))
	api.HandleFunc("GET /api/v1/cdr/queue-attempts", supervisor(s.handleCDRQueueAttempts))
	api.HandleFunc("GET /api/v1/recordings/{recording_id}", supervisor(s.handleRecordingGet))
	api.HandleFunc("POST /api/v1/recordings/{recording_id}/ticket", supervisor(s.handleRecordingTicket))
	api.HandleFunc("GET /api/v1/recordings/{recording_id}/stream", s.handleRecordingStream)
	api.HandleFunc("GET /api/v1/reports/calls", supervisor(s.handleReportCalls))
	api.HandleFunc("GET /api/v1/reports/queues", supervisor(s.handleReportQueues))
	api.HandleFunc("GET /api/v1/reports/agents", supervisor(s.handleReportAgents))
	api.HandleFunc("GET /api/v1/reports/agents/{user_id}/intervals", supervisor(s.handleReportAgentIntervals))
	api.HandleFunc("GET /api/v1/queues/waiting", supervisor(s.handleQueueWaiting))
	api.HandleFunc("GET /api/v1/queues", supervisor(s.handleQueues))
	api.HandleFunc("GET /api/v1/queues/options", supervisor(s.handleQueueOptions))
	api.HandleFunc("GET /api/v1/queues/{name}", supervisor(s.handleQueue))
	api.HandleFunc("GET /api/v1/queues/{name}/state", supervisor(s.handleQueueState))
	api.HandleFunc("GET /api/v1/monitors", supervisor(s.handleMonitors))
	api.HandleFunc("POST /api/v1/monitors", supervisor(s.handleMonitorCreate))
	api.HandleFunc("GET /api/v1/monitors/{id}", supervisor(s.handleMonitor))
	api.HandleFunc("POST /api/v1/monitors/{id}/stop", supervisor(s.handleMonitorStop))
	api.HandleFunc("PUT /api/v1/monitors/{id}/mode", supervisor(s.handleMonitorMode))
	api.HandleFunc("GET /api/v1/calls", supervisor(s.handleCalls))
	api.HandleFunc("GET /api/v1/calls/{call_id}", supervisor(s.handleCall))
	api.HandleFunc("POST /api/v1/calls", supervisor(s.handleOriginate))
	api.HandleFunc("POST /api/v1/calls/{call_id}/hangup", supervisor(s.handleHangup))
	api.HandleFunc("POST /api/v1/calls/{call_id}/transfer", supervisor(s.handleTransfer))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/hold", supervisor(s.handleLegHold))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/unhold", supervisor(s.handleLegUnhold))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/mute", supervisor(s.handleLegMute))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/unmute", supervisor(s.handleLegUnmute))
	api.HandleFunc("GET /api/v1/agents", supervisor(s.handleAgents))

	// Device control is addressed by device number.
	api.HandleFunc("POST /api/v1/devices/{number}/answer", supervisor(s.handleDeviceAnswer))
	api.HandleFunc("POST /api/v1/devices/{number}/hangup", supervisor(s.handleDeviceHangup))
	api.HandleFunc("POST /api/v1/devices/{number}/transfer", supervisor(s.handleDeviceTransfer))
	api.HandleFunc("POST /api/v1/devices/{number}/hold", supervisor(s.handleDeviceHold))
	api.HandleFunc("POST /api/v1/devices/{number}/unhold", supervisor(s.handleDeviceUnhold))
	api.HandleFunc("POST /api/v1/devices/{number}/mute", supervisor(s.handleDeviceMute))
	api.HandleFunc("POST /api/v1/devices/{number}/unmute", supervisor(s.handleDeviceUnmute))
	api.HandleFunc("POST /api/v1/users/{id}/agent/login", supervisor(s.handleUserAgentLogin))
	api.HandleFunc("POST /api/v1/users/{id}/agent/logout", supervisor(s.handleUserAgentLogout))
	api.HandleFunc("POST /api/v1/users/{id}/agent/pause", supervisor(s.handleUserAgentPause))
	api.HandleFunc("POST /api/v1/users/{id}/agent/resume", supervisor(s.handleUserAgentResume))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/login", supervisor(s.handleDeviceAgentLogin))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/logout", supervisor(s.handleDeviceAgentLogout))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/pause", supervisor(s.handleDeviceAgentPause))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/resume", supervisor(s.handleDeviceAgentResume))

	// Self-service routes operate on the token's current/primary device.
	api.HandleFunc("GET /api/v1/me/device", s.handleOwnDevice)
	api.HandleFunc("POST /api/v1/me/device/answer", s.handleOwnDeviceAnswer)
	api.HandleFunc("POST /api/v1/me/device/hangup", s.handleOwnDeviceHangup)
	api.HandleFunc("POST /api/v1/me/device/transfer", s.handleOwnDeviceTransfer)
	api.HandleFunc("POST /api/v1/me/device/hold", s.handleOwnDeviceHold)
	api.HandleFunc("POST /api/v1/me/device/unhold", s.handleOwnDeviceUnhold)
	api.HandleFunc("POST /api/v1/me/device/mute", s.handleOwnDeviceMute)
	api.HandleFunc("POST /api/v1/me/device/unmute", s.handleOwnDeviceUnmute)
	api.HandleFunc("POST /api/v1/me/agent/login", s.handleOwnAgentLogin)
	api.HandleFunc("POST /api/v1/me/agent/logout", s.handleOwnAgentLogout)
	api.HandleFunc("POST /api/v1/me/agent/pause", s.handleOwnAgentPause)
	api.HandleFunc("POST /api/v1/me/agent/resume", s.handleOwnAgentResume)

	// Deprecated aliases retained for one development cycle.

	var apiHandler http.Handler
	if s.authService != nil {
		apiHandler = s.loggingMiddleware(s.auditMiddleware(s.authService.Middleware(api)))
	} else {
		apiHandler = s.loggingMiddleware(s.auditMiddleware(auth.RequirePrincipal(api)))
	}

	root := http.NewServeMux()
	root.Handle("/api/v1/", apiHandler)
	root.Handle("/", s.loggingMiddleware(public))
	return s.requestIDMiddleware(s.recoverMiddleware(root))
}
