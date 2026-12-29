package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	acdmodel "github.com/sjlit/opencc/internal/acd/model"
	auditmodel "github.com/sjlit/opencc/internal/audit"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/authz"
	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configstate"
	dispositionmodel "github.com/sjlit/opencc/internal/disposition"
	"github.com/sjlit/opencc/internal/esl"
	flowmodel "github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/push"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/recording"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/routing"
	telapi "github.com/sjlit/opencc/internal/telephony/api"
	telregistry "github.com/sjlit/opencc/internal/telephony/registry"
	teltypes "github.com/sjlit/opencc/internal/telephony/types"
)

// QueueService is the queue administration surface used by HTTP handlers. The
// production implementation lives in internal/queueservice.
type QueueService interface {
	ListQueues(ctx context.Context, domain string) ([]queue.QueueDefinition, error)
	ListQueuesPage(ctx context.Context, filter queue.QueueListFilter) ([]queue.QueueDefinition, int64, error)
	LoadQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error)
	CreateQueue(ctx context.Context, def queue.QueueDefinition) (*queue.QueueDefinition, error)
	UpdateQueue(ctx context.Context, domain, name string, def queue.QueueDefinition) (*queue.QueueDefinition, error)
	ReplaceQueueMembers(ctx context.Context, domain, name string, members []queue.QueueMember, revision uint64) (*queue.QueueDefinition, error)
	DeleteQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error)
}

type QueueStateProvider interface {
	QueueState(ctx context.Context, domain, name string) (acdmodel.QueueState, error)
}

// QueueWaitingProvider exposes the current queued callers for one domain. It
// backs the REST fallback used by the console when the event stream is down.
type QueueWaitingProvider interface {
	WaitingCalls(ctx context.Context, domain string) ([]acdmodel.WaitingCall, error)
}

type DeviceStore interface {
	GetDevice(ctx context.Context, domain, number string) (*routing.Device, error)
	ListDevices(ctx context.Context, domain string) ([]routing.Device, error)
	ListDevicesPage(ctx context.Context, filter routing.DeviceListFilter) ([]routing.Device, int64, error)
	CreateDevice(ctx context.Context, device routing.Device) error
	UpdateDevice(ctx context.Context, device routing.Device) error
	DeleteDevice(ctx context.Context, domain, number string) error
}

type CDRStore interface {
	ListCalls(ctx context.Context, filter cdrquery.CDRCallFilter) ([]cdrquery.CDRCall, int64, error)
	GetCall(ctx context.Context, domain, node, callID string) (*cdrquery.CDRCallDetail, error)
	ListQueueAttempts(
		ctx context.Context,
		filter cdrquery.CDRQueueAttemptFilter,
	) ([]cdrquery.CDRQueueAttempt, int64, error)
}

// NodeManager exposes FreeSWITCH node status and connected ESL clients.
type NodeManager interface {
	Stats() []esl.Stats
	Get(name string) (*esl.Client, bool)
}

// PushService is the realtime event-push surface used by HTTP handlers. The
// concrete implementation is push.Hub.
type PushService interface {
	Connect(ctx context.Context, principal identity.Principal) (*push.Client, error)
	DisconnectSession(sessionID, reason string)
	DisconnectRole(roleID uint64, reason string)
	DisconnectUser(userID uint64, exceptSessionID, reason string)
}

// EventTicketService issues and consumes short-lived WebSocket tickets.
type EventTicketService interface {
	Issue(principal identity.Principal) (string, time.Time, error)
	Consume(token string) (identity.Principal, bool)
}

// CallQuery is the read-side call snapshot surface used by HTTP handlers.
type CallQuery interface {
	Count() int
	Snapshots(domain, node string) []teltypes.CallInfo
	GetCall(key teltypes.CallKey) (teltypes.CallInfo, bool)
	FindCallKeys(domain, id string) []teltypes.CallKey
}

// AgentDirectory is the agent/device runtime view used by HTTP handlers.
type AgentDirectory interface {
	AgentInfo(domain string, userID uint64) (telregistry.AgentView, bool)
	DisableAgentACD(domain string, userID uint64) bool
	RestoreAgentACD(domain string, userID uint64)
	UserByDevice(domain, number string) (telregistry.DeviceUser, bool)
	DeviceByUser(domain string, userID uint64) (string, bool)
}

// RegistrationWriter applies edge SIP registration updates.
type RegistrationWriter interface {
	ApplyRegistration(ctx context.Context, domain, number string, reg telregistry.Registration) (bool, error)
	ClearRegistrationFromSource(ctx context.Context, domain, number string, source telregistry.RegistrationSource, scope string, identity telregistry.RegistrationEventIdentity) (bool, error)
}

// CallRuntime composes the runtime call/agent/registration ports used by the
// HTTP API. The concrete implementation is the telephony runtime manager, exposed only
// through these narrow interfaces.
type CallRuntime interface {
	CallQuery
	AgentDirectory
	RegistrationWriter
}

// FlowService is the flow administration surface used by HTTP handlers. The
// production implementation lives in internal/flowservice.
type FlowService interface {
	ListFlowsPage(ctx context.Context, filter flowmodel.FlowListFilter) ([]flowmodel.FlowSummary, int64, error)
	ListFlowVersionsPage(ctx context.Context, domain, flowID string, limit, offset int) ([]flowmodel.FlowVersionInfo, int64, error)
	LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*flowmodel.FlowVersion, error)
	CreateFlow(ctx context.Context, domain, flowID string, def flowmodel.FlowDef) (*flowmodel.FlowVersion, flowmodel.LintResult, error)
	CreateFlowVersion(ctx context.Context, domain, flowID string, def flowmodel.FlowDef) (*flowmodel.FlowVersion, flowmodel.LintResult, error)
	Publish(ctx context.Context, domain, flowID string, version int, rollback bool) (*flowmodel.FlowVersion, error)
	ValidateDefinition(ctx context.Context, domain, flowID string, def flowmodel.FlowDef) (flowmodel.LintResult, error)
	ValidateVersion(ctx context.Context, domain, flowID string, version int) (flowmodel.LintResult, error)
	Catalog() flowmodel.KindCatalog
}

type InboundRouteStore interface {
	ListInboundRoutes(ctx context.Context, domain string) ([]routing.InboundRoute, error)
	ListInboundRoutesPage(ctx context.Context, filter routing.InboundRouteListFilter) ([]routing.InboundRoute, int64, error)
	GetInboundRoute(ctx context.Context, domain, destination string) (*routing.InboundRoute, error)
	CreateInboundRoute(ctx context.Context, route routing.InboundRoute) error
	UpdateInboundRoute(ctx context.Context, route routing.InboundRoute) error
	DeleteInboundRoute(ctx context.Context, domain, destination string) error
}

type TrunkStore interface {
	ListTrunks(ctx context.Context, domain string) ([]routing.Trunk, error)
	ListTrunksPage(ctx context.Context, filter routing.TrunkListFilter) ([]routing.Trunk, int64, error)
	GetTrunk(ctx context.Context, domain, name string) (*routing.Trunk, error)
	CreateTrunk(ctx context.Context, trunk routing.Trunk) error
	UpdateTrunk(ctx context.Context, trunk routing.Trunk) error
	DeleteTrunk(ctx context.Context, domain, name string) error
}

type ConfigController interface {
	Current() *configstate.ConfigSnapshot
	Notify()
	Status() configstate.ConfigStatus
}

type OutboundRouteStore interface {
	ListOutboundRoutes(ctx context.Context, domain string) ([]routing.OutboundRoute, error)
	ListOutboundRoutesPage(ctx context.Context, filter routing.OutboundRouteListFilter) ([]routing.OutboundRoute, int64, error)
	GetOutboundRoute(ctx context.Context, domain, name string) (*routing.OutboundRoute, error)
	CreateOutboundRoute(ctx context.Context, route routing.OutboundRoute) error
	UpdateOutboundRoute(ctx context.Context, route routing.OutboundRoute) error
	DeleteOutboundRoute(ctx context.Context, domain, name string) error
}

// UserStore is the persistence surface used by the user management API.
type UserStore interface {
	GetUserByID(ctx context.Context, id uint64) (*identity.User, error)
	GetUserByUsername(ctx context.Context, username string) (*identity.User, error)
	GetUserByPrimaryDeviceNumber(ctx context.Context, domain, number string) (*identity.User, error)
	ListUsers(ctx context.Context, domain string) ([]identity.User, error)
	ListUsersPage(ctx context.Context, filter identity.UserListFilter) ([]identity.User, int64, error)
	CreateUser(ctx context.Context, user identity.User) error
	UpdateUser(ctx context.Context, user identity.User) error
	DeleteUser(ctx context.Context, id uint64) error
}

// RoleStore is the persistence surface for roles and role permissions.
type RoleStore interface {
	ListRoles(ctx context.Context, domain string) ([]identity.Role, error)
	ListRolesPage(ctx context.Context, filter identity.RoleListFilter) ([]identity.Role, int64, error)
	GetRole(ctx context.Context, id uint64) (*identity.Role, error)
	GetRoleByCode(ctx context.Context, domain, code string) (*identity.Role, error)
	CreateRole(ctx context.Context, role identity.Role) error
	UpdateRole(ctx context.Context, role identity.Role) error
	DeleteRole(ctx context.Context, id uint64) error
}

// DepartmentStore is the persistence surface for the department tree.
type DepartmentStore interface {
	ListDepartments(ctx context.Context, domain string) ([]identity.Department, error)
	GetDepartment(ctx context.Context, id uint64) (*identity.Department, error)
	CreateDepartment(ctx context.Context, dept identity.Department) error
	UpdateDepartment(ctx context.Context, dept identity.Department) error
	DeleteDepartment(ctx context.Context, id uint64) error
}

// DispositionService is the disposition-code and agent wrap-up surface used by
// HTTP handlers. The production implementation lives in
// internal/dispositionservice.
type DispositionService interface {
	ListDispositionCodes(ctx context.Context, filter dispositionmodel.DispositionCodeFilter) ([]dispositionmodel.DispositionCode, error)
	GetDispositionCode(ctx context.Context, domain string, id uint64) (*dispositionmodel.DispositionCode, error)
	CreateDispositionCode(ctx context.Context, code dispositionmodel.DispositionCode) (*dispositionmodel.DispositionCode, error)
	UpdateDispositionCode(ctx context.Context, code dispositionmodel.DispositionCode) error
	DeleteDispositionCode(ctx context.Context, domain string, id uint64) error
	OwnDispositionCodes(ctx context.Context, domain string, userID uint64, queueName string) ([]dispositionmodel.DispositionCode, error)
	SubmitWrapUp(ctx context.Context, domain string, userID uint64, code, note string, finish bool) (string, *telregistry.AgentView, error)
	SubmitWrapUpDone(ctx context.Context, domain string, userID uint64) (string, *telregistry.AgentView, error)
}

// AuditStore persists and queries API audit records.
type AuditStore interface {
	Write(ctx context.Context, entry auditmodel.Log) error
	List(ctx context.Context, filter auditmodel.Filter) ([]auditmodel.Log, int64, error)
}

// MonitorService is the supervisor eavesdrop control surface.
type MonitorService interface {
	Start(ctx context.Context, req telapi.MonitorRequest) (telapi.MonitorState, error)
	Stop(ctx context.Context, domain, id string) error
	SetMode(ctx context.Context, domain, id string, mode telapi.MonitorMode, whisperTo telapi.WhisperTarget) (telapi.MonitorState, error)
	Get(ctx context.Context, domain, id string) (telapi.MonitorState, error)
	List(ctx context.Context, domain string, all bool) []telapi.MonitorState
}

// RecordingStore is the recording metadata surface used by playback handlers.
type RecordingStore interface {
	GetRecording(ctx context.Context, domain, recordingID string) (*recording.Recording, error)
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
	Login(ctx context.Context, username, password string, meta auth.SessionMeta) (*identity.User, auth.TokenPair, error)
	Refresh(ctx context.Context, refreshToken string) (*identity.User, auth.TokenPair, error)
	Authenticate(ctx context.Context, rawToken string) (auth.Principal, error)
	PrincipalBySession(ctx context.Context, sessionID string) (auth.Principal, error)
	Logout(ctx context.Context, sessionID string) error
	ChangePassword(ctx context.Context, userID uint64, currentSessionID, oldPassword, newPassword string) error
	RevokeUserSessions(ctx context.Context, userID uint64, exceptSessionID string) error
	InvalidateUser(userID uint64)
	InvalidateRole(roleID uint64)
}

// DirectoryNotifier receives non-blocking user-directory change notifications
// so realtime agent state can refresh without polling the database.
type DirectoryNotifier interface {
	NotifyUserDirectoryChanged(domain string)
}

type Deps struct {
	Config            *config.Config
	Logger            *slog.Logger
	Nodes             NodeManager
	Calls             CallRuntime
	Service           telapi.CallService
	DeviceControl     telapi.DeviceService
	Queues            QueueService
	QueueStates       QueueStateProvider
	QueueWaiting      QueueWaitingProvider
	Devices           DeviceStore
	CDR               CDRStore
	Flows             FlowService
	FlowCatalog       func() flowmodel.KindCatalog
	FlowRuns          FlowRunStore
	InboundRoutes     InboundRouteStore
	Trunks            TrunkStore
	OutboundRoutes    OutboundRouteStore
	Monitors          MonitorService
	ConfigController  ConfigController
	FSXML             fsxml.Provider
	Ping              func(context.Context) error
	DomainExists      func(context.Context, string) (bool, error)
	Auth              AuthService
	Users             UserStore
	Roles             RoleStore
	Departments       DepartmentStore
	Dispositions      DispositionService
	Calendars         CalendarStore
	CallerLists       CallerListStore
	Audit             AuditStore
	Push              PushService
	Tickets           EventTicketService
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
	nodes              NodeManager
	calls              CallQuery
	agents             AgentDirectory
	registrations      RegistrationWriter
	service            telapi.CallService
	deviceControl      telapi.DeviceService
	queues             QueueService
	queueStates        QueueStateProvider
	queueWaiting       QueueWaitingProvider
	devices            DeviceStore
	cdr                CDRStore
	flows              FlowService
	flowCatalog        func() flowmodel.KindCatalog
	flowRuns           FlowRunStore
	inboundRoutes      InboundRouteStore
	trunks             TrunkStore
	outboundRoutes     OutboundRouteStore
	monitors           MonitorService
	configController   ConfigController
	fsxml              fsxml.Provider
	pingDB             func(context.Context) error
	domainExists       func(context.Context, string) (bool, error)
	authService        AuthService
	users              UserStore
	roles              RoleStore
	departments        DepartmentStore
	dispositions       DispositionService
	calendars          CalendarStore
	callerLists        CallerListStore
	audit              AuditStore
	push               PushService
	tickets            EventTicketService
	console            fs.FS
	recordings         RecordingStore
	retention          RetentionStatusProvider
	reportService      ReportService
	directoryNotifier  DirectoryNotifier
	nodeReady          func() bool
	nodeState          func(node string) string
	recordingTickets   *recordingTicketStore
	auditCh            chan auditmodel.Log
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
		agents:            deps.Calls,
		registrations:     deps.Calls,
		service:           deps.Service,
		deviceControl:     deps.DeviceControl,
		queues:            deps.Queues,
		queueStates:       deps.QueueStates,
		queueWaiting:      deps.QueueWaiting,
		devices:           deps.Devices,
		cdr:               deps.CDR,
		flows:             deps.Flows,
		flowCatalog:       deps.FlowCatalog,
		flowRuns:          deps.FlowRuns,
		inboundRoutes:     deps.InboundRoutes,
		trunks:            deps.Trunks,
		outboundRoutes:    deps.OutboundRoutes,
		monitors:          deps.Monitors,
		configController:  deps.ConfigController,
		fsxml:             deps.FSXML,
		pingDB:            deps.Ping,
		domainExists:      deps.DomainExists,
		authService:       deps.Auth,
		users:             deps.Users,
		roles:             deps.Roles,
		departments:       deps.Departments,
		dispositions:      deps.Dispositions,
		calendars:         deps.Calendars,
		callerLists:       deps.CallerLists,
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
		s.auditCh = make(chan auditmodel.Log, 1024)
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

func (s *Server) writeAudit(entry auditmodel.Log) {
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

	// Authentication-only endpoints (no permission code).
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
	api.HandleFunc("POST /api/v1/events/tickets", s.handleEventTicket)
	api.HandleFunc("GET /api/v1/events/ws", s.handleEventWS)

	// Self-service endpoints operate on the token's own account/primary device.
	api.HandleFunc("GET /api/v1/me/device", s.handleOwnDevice)
	api.HandleFunc("POST /api/v1/me/device/answer", s.handleOwnDeviceAnswer)
	api.HandleFunc("POST /api/v1/me/device/hangup", s.handleOwnDeviceHangup)
	api.HandleFunc("POST /api/v1/me/device/transfer", s.handleOwnDeviceTransfer)
	api.HandleFunc("POST /api/v1/me/device/hold", s.handleOwnDeviceHold)
	api.HandleFunc("POST /api/v1/me/device/unhold", s.handleOwnDeviceUnhold)
	api.HandleFunc("POST /api/v1/me/device/mute", s.handleOwnDeviceMute)
	api.HandleFunc("POST /api/v1/me/device/unmute", s.handleOwnDeviceUnmute)
	api.HandleFunc("POST /api/v1/me/device/dtmf", s.handleOwnDeviceDTMF)
	api.HandleFunc("POST /api/v1/me/device/consult", s.handleOwnDeviceConsultStart)
	api.HandleFunc("POST /api/v1/me/device/consult/complete", s.handleOwnDeviceConsultComplete)
	api.HandleFunc("POST /api/v1/me/device/consult/cancel", s.handleOwnDeviceConsultCancel)
	api.HandleFunc("GET /api/v1/me/device/consult", s.handleOwnDeviceConsult)
	api.HandleFunc("POST /api/v1/me/device/release", s.handleOwnDeviceRelease)
	api.HandleFunc("POST /api/v1/me/agent/login", s.handleOwnAgentLogin)
	api.HandleFunc("POST /api/v1/me/agent/logout", s.handleOwnAgentLogout)
	api.HandleFunc("POST /api/v1/me/agent/pause", s.handleOwnAgentPause)
	api.HandleFunc("POST /api/v1/me/agent/resume", s.handleOwnAgentResume)
	api.HandleFunc("POST /api/v1/me/agent/wrap-up", s.handleOwnAgentWrapUp)
	api.HandleFunc("POST /api/v1/me/agent/wrap-up/done", s.handleOwnAgentWrapUpDone)
	api.HandleFunc("GET /api/v1/me/disposition-codes", s.handleOwnDispositionCodes)

	// System status: one operation permission per diagnostic/write interface.
	api.HandleFunc("GET /api/v1/system/status", s.allowAction(authz.PermSystemStatusRuntime)(s.handleSystemStatus))
	// Node selection is also needed by the live-call page, so monitor.call.view
	// grants the summary-only /system/nodes response.
	api.HandleFunc("GET /api/v1/system/nodes", s.allowActionOrView(authz.PermSystemStatusNodes, authz.PageMonitorCall)(s.handleSystemNodes))
	api.HandleFunc("GET /api/v1/system/config/status", s.allowAction(authz.PermSystemStatusConfig)(s.handleConfigStatus))
	api.HandleFunc("POST /api/v1/system/config/reload", s.allowAction(authz.PermSystemStatusReload)(s.handleConfigReload))
	api.HandleFunc("GET /api/v1/system/retention/status", s.allowAction(authz.PermSystemStatusRetention)(s.handleRetentionStatus))
	if s.cfg.Debug.Enabled {
		api.HandleFunc("POST /api/v1/system/esl/api", s.allowAction(authz.PermSystemStatusEsl)(s.handleESLAPI))
	}

	// Organization: roles, departments, users.
	api.HandleFunc("GET /api/v1/roles", s.allowView(authz.PageOrganizeRole)(s.handleRoles))
	api.HandleFunc("POST /api/v1/roles", s.allowAction(authz.PermOrganizeRoleCreate)(s.handleRoleCreate))
	api.HandleFunc("GET /api/v1/roles/options", s.allowView(authz.PageOrganizeRole, authz.PageOrganizeUser)(s.handleRoleOptions))
	api.HandleFunc("GET /api/v1/roles/{id}", s.allowView(authz.PageOrganizeRole)(s.handleRole))
	api.HandleFunc("PUT /api/v1/roles/{id}", s.allowAction(authz.PermOrganizeRoleEdit)(s.handleRoleUpdate))
	api.HandleFunc("DELETE /api/v1/roles/{id}", s.allowAction(authz.PermOrganizeRoleDelete)(s.handleRoleDelete))

	api.HandleFunc("GET /api/v1/departments", s.allowView(authz.PageOrganizeDepartment, authz.PageOrganizeUser)(s.handleDepartments))
	api.HandleFunc("POST /api/v1/departments", s.allowAction(authz.PermOrganizeDepartmentCreate)(s.handleDepartmentCreate))
	api.HandleFunc("GET /api/v1/departments/options", s.allowView(authz.PageOrganizeDepartment, authz.PageOrganizeUser)(s.handleDepartmentOptions))
	api.HandleFunc("GET /api/v1/departments/{id}", s.allowView(authz.PageOrganizeDepartment)(s.handleDepartment))
	api.HandleFunc("PUT /api/v1/departments/{id}", s.allowAction(authz.PermOrganizeDepartmentEdit)(s.handleDepartmentUpdate))
	api.HandleFunc("DELETE /api/v1/departments/{id}", s.allowAction(authz.PermOrganizeDepartmentDelete)(s.handleDepartmentDelete))

	api.HandleFunc("GET /api/v1/users", s.allowView(authz.PageOrganizeUser)(s.handleUsers))
	api.HandleFunc("POST /api/v1/users", s.allowAction(authz.PermOrganizeUserCreate)(s.handleUserCreate))
	api.HandleFunc("GET /api/v1/users/options", s.allowView(authz.PageOrganizeUser, authz.PageSettingQueue)(s.handleUserOptions))
	api.HandleFunc("GET /api/v1/users/{id}", s.allowView(authz.PageOrganizeUser)(s.handleUser))
	api.HandleFunc("PUT /api/v1/users/{id}", s.allowAction(authz.PermOrganizeUserEdit)(s.handleUserUpdate))
	api.HandleFunc("DELETE /api/v1/users/{id}", s.allowAction(authz.PermOrganizeUserDelete)(s.handleUserDelete))

	// Audit.
	api.HandleFunc("GET /api/v1/audit-logs", s.allowView(authz.PageSystemAuditLog)(s.handleAuditLogs))

	// Settings: devices, trunks, queues.
	api.HandleFunc("GET /api/v1/devices", s.allowView(authz.PageSettingDevice)(s.handleDevices))
	api.HandleFunc("POST /api/v1/devices", s.allowAction(authz.PermSettingDeviceCreate)(s.handleDeviceCreate))
	api.HandleFunc("GET /api/v1/devices/options", s.allowView(authz.PageSettingDevice, authz.PageOrganizeUser, authz.PageMonitorAgent, authz.PageMonitorCall)(s.handleDeviceOptions))
	api.HandleFunc("GET /api/v1/devices/{number}", s.allowView(authz.PageSettingDevice)(s.handleDevice))
	api.HandleFunc("PUT /api/v1/devices/{number}", s.allowAction(authz.PermSettingDeviceEdit)(s.handleDeviceUpdate))
	api.HandleFunc("DELETE /api/v1/devices/{number}", s.allowAction(authz.PermSettingDeviceDelete)(s.handleDeviceDelete))

	api.HandleFunc("GET /api/v1/trunks", s.allowView(authz.PageSettingTrunk)(s.handleTrunks))
	api.HandleFunc("POST /api/v1/trunks", s.allowAction(authz.PermSettingTrunkCreate)(s.handleTrunkCreate))
	api.HandleFunc("GET /api/v1/trunks/options", s.allowView(authz.PageSettingTrunk, authz.PageRouteOutbound, authz.PageRouteFlow)(s.handleTrunkOptions))
	api.HandleFunc("GET /api/v1/trunks/{name}", s.allowView(authz.PageSettingTrunk)(s.handleTrunk))
	api.HandleFunc("GET /api/v1/trunks/{name}/state", s.allowView(authz.PageSettingTrunk)(s.handleTrunkState))
	api.HandleFunc("PUT /api/v1/trunks/{name}", s.allowAction(authz.PermSettingTrunkEdit)(s.handleTrunkUpdate))
	api.HandleFunc("DELETE /api/v1/trunks/{name}", s.allowAction(authz.PermSettingTrunkDelete)(s.handleTrunkDelete))

	api.HandleFunc("POST /api/v1/queues", s.allowAction(authz.PermSettingQueueCreate)(s.handleQueueCreate))
	api.HandleFunc("PUT /api/v1/queues/{name}", s.allowAction(authz.PermSettingQueueEdit)(s.handleQueueUpdate))
	api.HandleFunc("DELETE /api/v1/queues/{name}", s.allowAction(authz.PermSettingQueueDelete)(s.handleQueueDelete))
	api.HandleFunc("PUT /api/v1/queues/{name}/members", s.allowAction(authz.PermSettingQueueEdit)(s.handleQueueMembers))

	api.HandleFunc("GET /api/v1/disposition-codes", s.allowView(authz.PageSettingDisposition)(s.handleDispositionCodes))
	api.HandleFunc("POST /api/v1/disposition-codes", s.allowAction(authz.PermSettingDispositionCreate)(s.handleDispositionCodeCreate))
	api.HandleFunc("PUT /api/v1/disposition-codes/{id}", s.allowAction(authz.PermSettingDispositionEdit)(s.handleDispositionCodeUpdate))
	api.HandleFunc("DELETE /api/v1/disposition-codes/{id}", s.allowAction(authz.PermSettingDispositionDelete)(s.handleDispositionCodeDelete))

	api.HandleFunc("GET /api/v1/calendars", s.allowView(authz.PageRouteCalendar)(s.handleCalendars))
	api.HandleFunc("POST /api/v1/calendars", s.allowAction(authz.PermRouteCalendarCreate)(s.handleCalendarCreate))
	api.HandleFunc("GET /api/v1/calendars/{name}", s.allowView(authz.PageRouteCalendar)(s.handleCalendar))
	api.HandleFunc("PUT /api/v1/calendars/{name}", s.allowAction(authz.PermRouteCalendarEdit)(s.handleCalendarUpdate))
	api.HandleFunc("DELETE /api/v1/calendars/{name}", s.allowAction(authz.PermRouteCalendarDelete)(s.handleCalendarDelete))

	api.HandleFunc("GET /api/v1/caller-lists", s.allowView(authz.PageRouteCallerList)(s.handleCallerLists))
	api.HandleFunc("POST /api/v1/caller-lists", s.allowAction(authz.PermRouteCallerListCreate)(s.handleCallerListCreate))
	api.HandleFunc("GET /api/v1/caller-lists/{name}", s.allowView(authz.PageRouteCallerList)(s.handleCallerList))
	api.HandleFunc("PUT /api/v1/caller-lists/{name}", s.allowAction(authz.PermRouteCallerListEdit)(s.handleCallerListUpdate))
	api.HandleFunc("DELETE /api/v1/caller-lists/{name}", s.allowAction(authz.PermRouteCallerListDelete)(s.handleCallerListDelete))
	api.HandleFunc("GET /api/v1/caller-lists/{name}/entries", s.allowView(authz.PageRouteCallerList)(s.handleCallerListEntries))
	api.HandleFunc("POST /api/v1/caller-lists/{name}/entries", s.allowAction(authz.PermRouteCallerListEdit)(s.handleCallerListEntriesAdd))
	api.HandleFunc("PUT /api/v1/caller-lists/{name}/entries", s.allowAction(authz.PermRouteCallerListEdit)(s.handleCallerListEntriesReplace))
	api.HandleFunc("DELETE /api/v1/caller-lists/{name}/entries/{number}", s.allowAction(authz.PermRouteCallerListEdit)(s.handleCallerListEntryDelete))
	api.HandleFunc("POST /api/v1/caller-lists/{name}/import", s.allowAction(authz.PermRouteCallerListEdit)(s.handleCallerListImport))
	api.HandleFunc("GET /api/v1/caller-lists/{name}/export", s.allowView(authz.PageRouteCallerList)(s.handleCallerListExport))

	// Routing and flows.
	api.HandleFunc("GET /api/v1/outbound-routes", s.allowView(authz.PageRouteOutbound)(s.handleOutboundRoutes))
	api.HandleFunc("POST /api/v1/outbound-routes", s.allowAction(authz.PermRouteOutboundCreate)(s.handleOutboundRouteCreate))
	api.HandleFunc("GET /api/v1/outbound-routes/{name}", s.allowView(authz.PageRouteOutbound)(s.handleOutboundRoute))
	api.HandleFunc("PUT /api/v1/outbound-routes/{name}", s.allowAction(authz.PermRouteOutboundEdit)(s.handleOutboundRouteUpdate))
	api.HandleFunc("DELETE /api/v1/outbound-routes/{name}", s.allowAction(authz.PermRouteOutboundDelete)(s.handleOutboundRouteDelete))
	api.HandleFunc("GET /api/v1/inbound-routes", s.allowView(authz.PageRouteInbound)(s.handleInboundRoutes))
	api.HandleFunc("POST /api/v1/inbound-routes", s.allowAction(authz.PermRouteInboundCreate)(s.handleInboundRouteCreate))
	api.HandleFunc("GET /api/v1/inbound-routes/{destination}", s.allowView(authz.PageRouteInbound)(s.handleInboundRoute))
	api.HandleFunc("PUT /api/v1/inbound-routes/{destination}", s.allowAction(authz.PermRouteInboundEdit)(s.handleInboundRouteUpdate))
	api.HandleFunc("DELETE /api/v1/inbound-routes/{destination}", s.allowAction(authz.PermRouteInboundDelete)(s.handleInboundRouteDelete))
	api.HandleFunc("GET /api/v1/flow-kinds", s.allowView(authz.PageRouteFlow)(s.handleFlowKinds))
	api.HandleFunc("GET /api/v1/flows", s.allowView(authz.PageRouteFlow)(s.handleFlows))
	api.HandleFunc("POST /api/v1/flows", s.allowAction(authz.PermRouteFlowCreate)(s.handleFlowCreate))
	api.HandleFunc("GET /api/v1/flows/options", s.allowView(authz.PageRouteFlow, authz.PageRouteInbound)(s.handleFlowOptions))
	api.HandleFunc("GET /api/v1/flows/{flow_id}", s.allowView(authz.PageRouteFlow)(s.handleFlow))
	api.HandleFunc("GET /api/v1/flows/{flow_id}/versions", s.allowView(authz.PageRouteFlow)(s.handleFlowVersions))
	api.HandleFunc("GET /api/v1/flows/{flow_id}/versions/options", s.allowView(authz.PageRouteFlow, authz.PageRouteInbound)(s.handleFlowVersionOptions))
	api.HandleFunc("GET /api/v1/flows/{flow_id}/versions/{version}", s.allowView(authz.PageRouteFlow)(s.handleFlowVersion))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/versions", s.allowAction(authz.PermRouteFlowEdit)(s.handleFlowVersionCreate))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/publish", s.allowAction(authz.PermRouteFlowPublish)(s.handleFlowPublish))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/rollback", s.allowAction(authz.PermRouteFlowRollback)(s.handleFlowRollback))
	api.HandleFunc("POST /api/v1/flows/{flow_id}/validate", s.allowView(authz.PageRouteFlow)(s.handleFlowValidate))

	// Records.
	api.HandleFunc("GET /api/v1/flow-runs", s.allowView(authz.PageRecordFlowRun)(s.handleFlowRuns))
	api.HandleFunc("GET /api/v1/flow-runs/stats", s.allowView(authz.PageRecordFlowRun)(s.handleFlowRunStats))
	api.HandleFunc("GET /api/v1/flow-runs/{run_id}", s.allowView(authz.PageRecordFlowRun)(s.handleFlowRun))
	api.HandleFunc("GET /api/v1/cdr/calls", s.allowView(authz.PageRecordCdr)(s.handleCDRCalls))
	api.HandleFunc("GET /api/v1/cdr/calls/{call_id}", s.allowView(authz.PageRecordCdr)(s.handleCDRCall))
	api.HandleFunc("GET /api/v1/cdr/queue-attempts", s.allowView(authz.PageRecordQueueAttempt)(s.handleCDRQueueAttempts))
	api.HandleFunc("GET /api/v1/recordings/{recording_id}", s.allowAction(authz.PermRecordCdrRecording)(s.handleRecordingGet))
	api.HandleFunc("POST /api/v1/recordings/{recording_id}/ticket", s.allowAction(authz.PermRecordCdrRecording)(s.handleRecordingTicket))
	api.HandleFunc("GET /api/v1/recordings/{recording_id}/stream", s.handleRecordingStream)

	// Reports.
	api.HandleFunc("GET /api/v1/reports/calls", s.allowView(authz.PageReportOperation, authz.PageMonitorWallboard)(s.handleReportCalls))
	api.HandleFunc("GET /api/v1/reports/queues", s.allowView(authz.PageReportOperation, authz.PageMonitorWallboard)(s.handleReportQueues))
	api.HandleFunc("GET /api/v1/reports/agents", s.allowView(authz.PageReportOperation, authz.PageMonitorWallboard)(s.handleReportAgents))
	api.HandleFunc("GET /api/v1/reports/agents/{user_id}/intervals", s.allowView(authz.PageReportOperation, authz.PageMonitorWallboard)(s.handleReportAgentIntervals))

	// Monitoring read paths shared across monitoring pages.
	api.HandleFunc("GET /api/v1/queues/waiting", s.allowView(authz.PageMonitorQueue, authz.PageMonitorRealtime, authz.PageMonitorWallboard, authz.PageMonitorAgent)(s.handleQueueWaiting))
	api.HandleFunc("GET /api/v1/queues", s.allowView(authz.PageMonitorQueue, authz.PageMonitorRealtime, authz.PageSettingQueue, authz.PageMonitorCall)(s.handleQueues))
	api.HandleFunc("GET /api/v1/queues/options", s.allowView(authz.PageMonitorQueue, authz.PageMonitorRealtime, authz.PageMonitorCall, authz.PageMonitorWallboard, authz.PageMonitorAgent, authz.PageSettingQueue, authz.PageReportOperation)(s.handleQueueOptions))
	api.HandleFunc("GET /api/v1/queues/{name}", s.allowView(authz.PageMonitorQueue, authz.PageMonitorRealtime, authz.PageSettingQueue)(s.handleQueue))
	api.HandleFunc("GET /api/v1/queues/{name}/state", s.allowView(authz.PageMonitorQueue, authz.PageMonitorRealtime, authz.PageMonitorWallboard, authz.PageSettingQueue)(s.handleQueueState))
	api.HandleFunc("GET /api/v1/monitors", s.allowView(authz.PageMonitorAgent, authz.PageMonitorCall, authz.PageMonitorRealtime, authz.PageMonitorWallboard)(s.handleMonitors))
	api.HandleFunc("GET /api/v1/monitors/{id}", s.allowView(authz.PageMonitorAgent, authz.PageMonitorCall)(s.handleMonitor))
	api.HandleFunc("GET /api/v1/calls", s.allowView(authz.PageMonitorCall, authz.PageMonitorRealtime, authz.PageMonitorWallboard)(s.handleCalls))
	api.HandleFunc("GET /api/v1/calls/{call_id}", s.allowView(authz.PageMonitorCall, authz.PageMonitorRealtime)(s.handleCall))
	api.HandleFunc("GET /api/v1/agents", s.allowView(authz.PageMonitorAgent, authz.PageMonitorRealtime, authz.PageMonitorWallboard, authz.PageReportOperation, authz.PageMonitorCall)(s.handleAgents))

	// Monitoring operations: shared monitor actions and per-action call/agent controls.
	api.HandleFunc("POST /api/v1/monitors/listen", s.allowAction(authz.PermMonitorListen)(s.monitorCreateHandler(telapi.MonitorListen)))
	api.HandleFunc("POST /api/v1/monitors/whisper", s.allowAction(authz.PermMonitorWhisper)(s.monitorCreateHandler(telapi.MonitorWhisper)))
	api.HandleFunc("POST /api/v1/monitors/barge", s.allowAction(authz.PermMonitorBarge)(s.monitorCreateHandler(telapi.MonitorBarge)))
	api.HandleFunc("POST /api/v1/monitors/{id}/stop", s.allowAction(authz.PermMonitorStop)(s.handleMonitorStop))
	api.HandleFunc("PUT /api/v1/monitors/{id}/mode/listen", s.allowAction(authz.PermMonitorListen)(s.monitorModeHandler(telapi.MonitorListen)))
	api.HandleFunc("PUT /api/v1/monitors/{id}/mode/whisper", s.allowAction(authz.PermMonitorWhisper)(s.monitorModeHandler(telapi.MonitorWhisper)))
	api.HandleFunc("PUT /api/v1/monitors/{id}/mode/barge", s.allowAction(authz.PermMonitorBarge)(s.monitorModeHandler(telapi.MonitorBarge)))

	api.HandleFunc("POST /api/v1/calls", s.allowAction(authz.PermMonitorCallOriginate)(s.handleOriginate))
	api.HandleFunc("POST /api/v1/calls/{call_id}/hangup", s.allowAction(authz.PermMonitorCallHangup)(s.handleHangup))
	api.HandleFunc("POST /api/v1/calls/{call_id}/transfer", s.allowAction(authz.PermMonitorCallTransfer)(s.handleTransfer))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/hold", s.allowAction(authz.PermMonitorCallHold)(s.handleLegHold))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/unhold", s.allowAction(authz.PermMonitorCallUnhold)(s.handleLegUnhold))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/mute", s.allowAction(authz.PermMonitorCallMute)(s.handleLegMute))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/unmute", s.allowAction(authz.PermMonitorCallUnmute)(s.handleLegUnmute))
	api.HandleFunc("POST /api/v1/calls/{call_id}/legs/{leg_id}/dtmf", s.allowAction(authz.PermMonitorCallDtmf)(s.handleLegDTMF))
	api.HandleFunc("POST /api/v1/devices/{number}/answer", s.allowAction(authz.PermMonitorCallAnswer)(s.handleDeviceAnswer))
	api.HandleFunc("POST /api/v1/devices/{number}/hangup", s.allowAction(authz.PermMonitorCallHangup)(s.handleDeviceHangup))
	api.HandleFunc("POST /api/v1/devices/{number}/transfer", s.allowAction(authz.PermMonitorCallTransfer)(s.handleDeviceTransfer))
	api.HandleFunc("POST /api/v1/devices/{number}/hold", s.allowAction(authz.PermMonitorCallHold)(s.handleDeviceHold))
	api.HandleFunc("POST /api/v1/devices/{number}/unhold", s.allowAction(authz.PermMonitorCallUnhold)(s.handleDeviceUnhold))
	api.HandleFunc("POST /api/v1/devices/{number}/mute", s.allowAction(authz.PermMonitorCallMute)(s.handleDeviceMute))
	api.HandleFunc("POST /api/v1/devices/{number}/unmute", s.allowAction(authz.PermMonitorCallUnmute)(s.handleDeviceUnmute))
	api.HandleFunc("POST /api/v1/devices/{number}/dtmf", s.allowAction(authz.PermMonitorCallDtmf)(s.handleDeviceDTMF))

	api.HandleFunc("POST /api/v1/users/{id}/agent/login", s.allowAction(authz.PermMonitorAgentLogin)(s.handleUserAgentLogin))
	api.HandleFunc("POST /api/v1/users/{id}/agent/logout", s.allowAction(authz.PermMonitorAgentLogout)(s.handleUserAgentLogout))
	api.HandleFunc("POST /api/v1/users/{id}/agent/pause", s.allowAction(authz.PermMonitorAgentPause)(s.handleUserAgentPause))
	api.HandleFunc("POST /api/v1/users/{id}/agent/resume", s.allowAction(authz.PermMonitorAgentResume)(s.handleUserAgentResume))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/login", s.allowAction(authz.PermMonitorAgentLogin)(s.handleDeviceAgentLogin))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/logout", s.allowAction(authz.PermMonitorAgentLogout)(s.handleDeviceAgentLogout))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/pause", s.allowAction(authz.PermMonitorAgentPause)(s.handleDeviceAgentPause))
	api.HandleFunc("POST /api/v1/devices/{number}/agent/resume", s.allowAction(authz.PermMonitorAgentResume)(s.handleDeviceAgentResume))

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
