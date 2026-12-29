package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/agentstate"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/bootstrap"
	"github.com/sjlit/opencc/internal/cdr/chstore"
	"github.com/sjlit/opencc/internal/cdr/ingest"
	"github.com/sjlit/opencc/internal/cdr/pipeline"
	"github.com/sjlit/opencc/internal/cdr/sqlstore"
	cdrworkflow "github.com/sjlit/opencc/internal/cdr/workflow"
	"github.com/sjlit/opencc/internal/clickhouse"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configsync"
	"github.com/sjlit/opencc/internal/directory"
	"github.com/sjlit/opencc/internal/dispositionservice"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/channelquery"
	"github.com/sjlit/opencc/internal/flowservice"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/gatewayreload"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/lease"
	"github.com/sjlit/opencc/internal/lifecycle"
	"github.com/sjlit/opencc/internal/monitorservice"
	"github.com/sjlit/opencc/internal/noderecovery"
	"github.com/sjlit/opencc/internal/push"
	"github.com/sjlit/opencc/internal/queueservice"
	projector "github.com/sjlit/opencc/internal/realtime/projector"
	recordingmeta "github.com/sjlit/opencc/internal/recording/meta"
	"github.com/sjlit/opencc/internal/registration"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/store"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpdomain "github.com/sjlit/opencc/internal/telephony/domain"
	tpedge "github.com/sjlit/opencc/internal/telephony/edge"
	tpmedia "github.com/sjlit/opencc/internal/telephony/media"
	tpmonitor "github.com/sjlit/opencc/internal/telephony/monitor"
	tprecording "github.com/sjlit/opencc/internal/telephony/recording"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
	webassets "github.com/sjlit/opencc/web"
)

type buildHooks struct {
	stage func(name string, st *store.Store) error
}

type appBuilder struct {
	ctx      context.Context
	cfg      *config.Config
	logger   *slog.Logger
	cleanups *lifecycle.Cleanups
	hooks    buildHooks
}

// New constructs the process-wide components. Partial initialization is
// unwound in reverse order on failure; successful construction transfers
// ownership to the returned App.
func New(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*App, error) {
	return newWithHooks(ctx, cfg, logger, buildHooks{})
}

func newWithHooks(ctx context.Context, cfg *config.Config, logger *slog.Logger, hooks buildHooks) (*App, error) {
	if err := validateSpoolDirs(cfg.CDR.Writer.SpoolDir); err != nil {
		return nil, err
	}
	b := &appBuilder{
		ctx:      ctx,
		cfg:      cfg,
		logger:   logger,
		cleanups: &lifecycle.Cleanups{},
		hooks:    hooks,
	}
	app, err := b.build()
	if err != nil {
		_ = b.cleanups.Unwind(context.Background(), logger)
		return nil, err
	}
	return app, nil
}

func (b *appBuilder) checkpoint(name string, st *store.Store) error {
	if b.hooks.stage == nil {
		return nil
	}
	return b.hooks.stage(name, st)
}

func (b *appBuilder) openStore() (*store.Store, error) {
	st, err := store.OpenWithLogger(b.ctx, b.cfg.Database, b.logger)
	if err != nil {
		return nil, err
	}
	b.cleanups.Add("control store", 10*time.Second, func(context.Context) error {
		return st.Close()
	})
	if err := st.Migrate(b.ctx); err != nil {
		return nil, err
	}
	return st, nil
}

func (b *appBuilder) openCDRBackend(st *store.Store, lookback time.Duration) (store.CDRBackend, string, io.Closer, error) {
	cfg := b.cfg
	switch cfg.CDR.Backend {
	case "clickhouse":
		chDB, _, chErr := clickhouse.Open(b.ctx, clickhouse.Options{
			DSN:             cfg.ClickHouse.DSN,
			Database:        cfg.ClickHouse.Database,
			Timezone:        cfg.ClickHouse.Timezone,
			Timeout:         cfg.ClickHouse.Timeout.Duration,
			MaxOpenConns:    cfg.ClickHouse.MaxOpenConns,
			MaxIdleConns:    cfg.ClickHouse.MaxIdleConns,
			ConnMaxLifetime: cfg.ClickHouse.ConnMaxLifetime.Duration,
		})
		if chErr != nil {
			return nil, "sql", nil, fmt.Errorf("initialize clickhouse: %w", chErr)
		}
		chBackend, chErr := chstore.New(st.GORM(), chDB, cfg.ClickHouse.Database, cfg.ClickHouse.Timezone, lookback)
		if chErr != nil {
			if chSQL, dbErr := chDB.DB(); dbErr == nil {
				_ = chSQL.Close()
			}
			return nil, "sql", nil, fmt.Errorf("configure clickhouse cdr backend: %w", chErr)
		}
		b.cleanups.Add("cdr backend", 15*time.Second, func(context.Context) error {
			return chBackend.Close()
		})
		if chErr = chBackend.Migrate(b.ctx, time.Now()); chErr != nil {
			return nil, "clickhouse", chBackend, fmt.Errorf("migrate clickhouse cdr schema: %w", chErr)
		}
		return chBackend, "clickhouse", chBackend, nil
	default:
		sqlBackend := sqlstore.New(st.GORM(), lookback)
		if err := sqlBackend.Migrate(b.ctx, time.Now()); err != nil {
			return nil, "sql", nil, fmt.Errorf("migrate sql cdr schema: %w", err)
		}
		return sqlBackend, "sql", nil, nil
	}
}

func (b *appBuilder) prepareControlPlane(st *store.Store, domainNames []string) error {
	ctx := b.ctx
	if err := st.Domains().Ensure(ctx, domainNames...); err != nil {
		return fmt.Errorf("ensure configured domains: %w", err)
	}
	if err := st.EnsureDefaultFlows(ctx, domainNames...); err != nil {
		return err
	}
	if err := st.FlowRuns().MarkInterrupted(ctx); err != nil {
		return fmt.Errorf("mark interrupted flow runs: %w", err)
	}
	interrupted, err := st.Recordings().MarkInProgressInterrupted(ctx, time.Now())
	if err != nil {
		return fmt.Errorf("mark interrupted recordings: %w", err)
	}
	if interrupted > 0 {
		b.logger.Info("marked interrupted recordings", "count", interrupted)
	}
	return nil
}

func (b *appBuilder) buildAuth(st *store.Store) (*auth.Service, error) {
	cfg := b.cfg
	service := auth.NewService(
		auth.NewTokens(
			cfg.Auth.JWT.Secret,
			cfg.Auth.JWT.Issuer,
			cfg.Auth.JWT.Audience,
			cfg.Auth.JWT.AccessTTL.Duration,
		),
		st.Users(),
		st.Roles(),
		st.Sessions(),
		cfg.Auth.JWT.RefreshTTL.Duration,
	)
	if err := auth.Bootstrap(b.ctx, st.Users(), st.Roles(), cfg.Auth.Bootstrap, b.logger); err != nil {
		return nil, fmt.Errorf("bootstrap auth: %w", err)
	}
	return service, nil
}

func (b *appBuilder) buildESLNodes() (*esl.NodeManager, []string) {
	cfg := b.cfg
	logger := b.logger
	clients := make([]*esl.Client, 0, len(cfg.FreeSWITCH.Nodes))
	allNodes := make([]string, 0, len(cfg.FreeSWITCH.Nodes))
	for _, node := range cfg.FreeSWITCH.Nodes {
		if !node.IsEnabled() {
			logger.Info("freeswitch node disabled", "node", node.Name)
			continue
		}
		allNodes = append(allNodes, node.Name)
		clients = append(clients, esl.NewClient(esl.Options{
			Name:             node.Name,
			Addr:             node.Addr,
			Password:         node.Password,
			EventBuffer:      cfg.FreeSWITCH.EventBuffer,
			WriterPool:       cfg.FreeSWITCH.WriterPool,
			CommandTimeout:   cfg.FreeSWITCH.CommandTimeout.Duration,
			HeartbeatTimeout: cfg.FreeSWITCH.HeartbeatTimeout.Duration,
			ReconnectMin:     cfg.FreeSWITCH.ReconnectMin.Duration,
			ReconnectMax:     cfg.FreeSWITCH.ReconnectMax.Duration,
			Logger:           logger,
		}))
	}
	nodes := esl.NewNodeManager(cfg.FreeSWITCH.EventBuffer, clients...)
	b.cleanups.Add("esl nodes", 10*time.Second, func(context.Context) error {
		nodes.Close()
		return nil
	})
	return nodes, allNodes
}

func (b *appBuilder) buildCDRPipeline(st *store.Store) (*pipeline.Writer, *pipeline.QueueAttemptWriter, *pipeline.FlowWriter, *pipeline.CheckpointWriter) {
	cfg := b.cfg
	logger := b.logger
	cdrStore := st.CDR()
	cdrWriter := pipeline.NewWriter(cdrStore, logger, pipeline.WriterOptions{
		QueueSize:         cfg.CDR.Writer.QueueSize,
		BatchSize:         cfg.CDR.Writer.BatchSize,
		FlushInterval:     cfg.CDR.Writer.FlushInterval.Duration,
		WriteTimeout:      cfg.CDR.Writer.WriteTimeout.Duration,
		MaxPendingRecords: cfg.CDR.Writer.MaxPendingRecords,
		MaxFlushRecords:   cfg.CDR.Writer.MaxFlushRecords,
		SpoolDir:          cdrSpoolSubdir(cfg.CDR.Writer.SpoolDir, "calls"),
	})
	queueAttemptWriter := pipeline.NewQueueAttemptWriter(cdrStore, logger, pipeline.QueueAttemptWriterOptions{
		QueueSize:         cfg.CDR.Writer.QueueSize,
		BatchSize:         cfg.CDR.Writer.BatchSize,
		FlushInterval:     cfg.CDR.Writer.FlushInterval.Duration,
		WriteTimeout:      cfg.CDR.Writer.WriteTimeout.Duration,
		MaxPendingRecords: cfg.CDR.Writer.MaxPendingRecords,
		MaxFlushRecords:   cfg.CDR.Writer.MaxFlushRecords,
		SpoolDir:          cdrSpoolSubdir(cfg.CDR.Writer.SpoolDir, "queue-attempts"),
	})
	flowWriter := pipeline.NewFlowWriter(cdrStore, logger, pipeline.FlowWriterOptions{SpoolDir: cdrSpoolSubdir(cfg.CDR.Writer.SpoolDir, "flows")})
	checkpointWriter := pipeline.NewCheckpointWriter(st, logger)
	b.cleanups.Add("cdr writer", 15*time.Second, cdrWriter.Close)
	b.cleanups.Add("queue attempt writer", 15*time.Second, queueAttemptWriter.Close)
	b.cleanups.Add("flow writer", 15*time.Second, flowWriter.Close)
	b.cleanups.Add("checkpoint writer", 5*time.Second, checkpointWriter.Close)
	return cdrWriter, queueAttemptWriter, flowWriter, checkpointWriter
}

func addCleanupCloser(cleanups *lifecycle.Cleanups, name string, timeout time.Duration, closer io.Closer) {
	if cleanups == nil || closer == nil {
		return
	}
	cleanups.Add(name, timeout, func(context.Context) error {
		return closer.Close()
	})
}

func (b *appBuilder) build() (*App, error) {
	ctx := b.ctx
	cfg := b.cfg
	logger := b.logger
	cleanups := b.cleanups

	st, err := b.openStore()
	if err != nil {
		return nil, err
	}
	if err := b.checkpoint("store", st); err != nil {
		return nil, err
	}
	lookback := cfg.Telephony.MaxCallDuration.Duration
	cdrBackend, cdrKind, cdrCloser, err := b.openCDRBackend(st, lookback)
	if err != nil {
		return nil, err
	}
	st.AttachCDRBackend(cdrKind, cdrBackend)
	if err := b.checkpoint("cdr", st); err != nil {
		return nil, err
	}
	domainNames := configuredDomainNames(cfg)
	if err := b.prepareControlPlane(st, domainNames); err != nil {
		return nil, err
	}
	if err := b.checkpoint("control_plane", st); err != nil {
		return nil, err
	}
	authService, err := b.buildAuth(st)
	if err != nil {
		return nil, err
	}
	if err := b.checkpoint("auth", st); err != nil {
		return nil, err
	}
	nodes, enabledNodeNames := b.buildESLNodes()
	if err := b.checkpoint("nodes", st); err != nil {
		return nil, err
	}
	domainRoutes := make([]tpdomain.DomainRoute, 0, len(cfg.Telephony.Domains))
	for _, domain := range cfg.Telephony.Domains {
		domainRoutes = append(domainRoutes, tpdomain.DomainRoute{
			Name:  domain.Name,
			Nodes: domain.Nodes,
		})
	}
	domains := tpdomain.NewDomainRouter(cfg.Telephony.DefaultDomain, domainRoutes, enabledNodeNames)
	cdrStore := st.CDR()
	gatewayReloader := gatewayreload.NewGatewayReloader(nodes, logger)
	cdrWriter, queueAttemptWriter, flowWriter, checkpointWriter := b.buildCDRPipeline(st)
	if err := b.checkpoint("cdr_pipeline", st); err != nil {
		return nil, err
	}
	directoryStore, directoryCloser, err := bootstrap.NewDirectoryStore(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}
	addCleanupCloser(cleanups, "directory store", 10*time.Second, directoryCloser)
	ownershipStore, ownershipCloser, err := bootstrap.NewOwnershipStore(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}
	addCleanupCloser(cleanups, "ownership store", 10*time.Second, ownershipCloser)
	if err := b.checkpoint("state_stores", st); err != nil {
		return nil, err
	}
	instanceID := bootstrap.ResolveInstanceID(cfg)
	var callsRef *tpruntime.Manager
	var recoveryRef *noderecovery.NodeRecovery
	var appRef *App
	leaseManager, err := lease.NewNodeLeaseManager(lease.NodeLeaseOptions{
		Store:         ownershipStore,
		InstanceID:    instanceID,
		Nodes:         enabledNodeNames,
		TTL:           cfg.State.NodeLeaseTTL.Duration,
		RenewInterval: cfg.State.NodeLeaseRenewInterval.Duration,
		Logger:        logger,
		OnChange: func(node string, owned bool, owner lease.NodeOwner) {
			if callsRef != nil {
				callsRef.SetNodeOwned(node, owned)
			}
			if recoveryRef != nil {
				recoveryRef.NotifyOwnershipChanged(node)
			}
			if owned {
				logger.Info("node ownership acquired", "node", node, "instance_id", owner.InstanceID, "epoch", owner.Epoch)
				if appRef != nil && appRef.cdrRecovery != nil {
					appRef.cdrRecovery.Notify(node)
				}
			} else {
				logger.Info("node ownership released", "node", node, "instance_id", instanceID, "epoch", owner.Epoch)
			}
		},
	})
	if err != nil {
		return nil, fmt.Errorf("initialize node lease manager: %w", err)
	}
	logger.Info("runtime instance identity", "instance_id", instanceID)
	directoryProjector := directory.NewDirectoryProjector(directoryStore, logger)
	pushHub := push.NewHub(push.HubOptions{
		Logger: logger,
		ValidateSession: func(ctx context.Context, sessionID string) bool {
			return authService.ValidateSessionID(ctx, sessionID)
		},
	})
	cleanups.Add("push hub", 5*time.Second, func(context.Context) error {
		pushHub.Close()
		return nil
	})
	callEventSink := projector.NewCallEventSink(pushHub, logger)
	callStateProjector := projector.NewCallStateProjector(newStateSinkFanout(pushHub, directoryProjector), logger)
	janitor := pipeline.NewJanitor(pipeline.JanitorOptions{
		Checkpoints: st,
		Calls:       cdrWriter,
		Attempts:    queueAttemptWriter,
		Channels:    channelquery.New(channelquery.NodeManagerLookup{Nodes: nodes}, logger, 10*time.Second),
		Logger:      logger,
		StaleAfter:  cfg.CDR.StaleAfter.Duration,
		Interval:    cfg.CDR.JanitorInterval.Duration,
	})
	forceHangup := func(info tptypes.CallInfo) {
		hasForceClose := false
		for _, leg := range info.Legs {
			if leg.ForceClosed {
				hasForceClose = true
				break
			}
		}
		if !hasForceClose {
			return
		}
		node, ok := nodes.Get(info.Node)
		if !ok || !node.Connected() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, leg := range info.Legs {
			if !leg.ForceClosed {
				continue
			}
			if err := node.Hangup(ctx, leg.LegID, "RECOVERY_ON_TIMER_EXPIRE"); err != nil {
				logger.Warn("force hangup failed",
					"node", info.Node,
					"call_id", info.CallID,
					"leg_id", leg.LegID,
					"error", err,
				)
			}
		}
	}
	registrationStore, registrationCloser, err := bootstrap.NewRegistrationStore(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}
	addCleanupCloser(cleanups, "registration store", 10*time.Second, registrationCloser)
	if err := b.checkpoint("registration_store", st); err != nil {
		return nil, err
	}
	edgeEnabled := cfg.Telephony.Edge.Enabled()
	registrationAuthority := tpregistry.RegistrationSourceFS
	if edgeEnabled {
		registrationAuthority = tpregistry.RegistrationSourceEdge
	}
	calls := tpruntime.NewManager(ctx, logger, tpruntime.ManagerOptions{
		PrimaryHangupGrace:    cfg.Telephony.PrimaryHangupGrace.Duration,
		MaxCallDuration:       cfg.Telephony.MaxCallDuration.Duration,
		DefaultDomain:         cfg.Telephony.DefaultDomain,
		Sink:                  newCallSinkFanout(pipeline.NewSink(cdrWriter, checkpointWriter), callEventSink, callStateProjector),
		ForceHangup:           forceHangup,
		RegistrationStore:     registrationStore,
		RegistrationEdge:      edgeEnabled,
		RegistrationAuthority: registrationAuthority,
	})
	cleanups.Add("call manager", 10*time.Second, func(context.Context) error {
		calls.Close()
		return nil
	})
	callsRef = calls
	edgeConfig := tpedge.Config{
		Gateway:      cfg.Telephony.Edge.Gateway,
		Address:      cfg.Telephony.Edge.Address,
		InviteDomain: cfg.Telephony.Edge.InviteDomain,
		Headers: tpedge.HeaderNames{
			Domain:       cfg.Telephony.Edge.Headers.Domain,
			CallID:       cfg.Telephony.Edge.Headers.CallID,
			DeviceNumber: cfg.Telephony.Edge.Headers.DeviceNumber,
		},
	}
	// ACD availability requires a live SIP registration by default. Sites
	// that use static/non-registering endpoints can opt out with
	// telephony.require_registration=false.
	requireRegistration := true
	if cfg.Telephony.RequireRegistration != nil {
		requireRegistration = *cfg.Telephony.RequireRegistration
	}
	calls.Devices().SetRequireRegistration(requireRegistration)
	connect := tpcontrol.NewConnectManager(ctx, calls, nodes, domains, logger, tpcontrol.WithConnectEdge(edgeConfig))
	cleanups.Add("connect manager", 10*time.Second, func(context.Context) error {
		connect.Close()
		return nil
	})
	var monitorStateChanged func(domain string)
	monitors := tpmonitor.NewMonitorManager(calls, nodes, domains, logger,
		tpmonitor.WithMonitorEdge(edgeConfig),
		tpmonitor.WithMonitorStateChange(func(domain string) {
			if monitorStateChanged != nil {
				monitorStateChanged(domain)
			}
		}),
	)
	cleanups.Add("monitor manager", 10*time.Second, func(context.Context) error {
		monitors.Close()
		return nil
	})
	recordingMetaWriter := recordingmeta.New(st.Recordings(), cfg.Recording.Root, logger)
	recordingMgr := tprecording.NewManager(calls, nodes, logger, tprecording.Options{
		Enabled: cfg.Recording.Enabled,
		Root:    cfg.Recording.Root,
		OnStart: func(meta tprecording.RecordingMeta) {
			recordingMetaWriter.Enqueue(meta, true)
		},
		OnStop: func(meta tprecording.RecordingMeta) {
			recordingMetaWriter.Enqueue(meta, false)
		},
	})
	cleanups.Add("recording manager", 15*time.Second, func(context.Context) error {
		recordingMgr.Close()
		return nil
	})
	queueMedia := tpmedia.NewQueueMedia(nodes, logger)
	consultMgr := tpcontrol.NewConsultManager(calls, nodes, connect, logger,
		tpcontrol.WithConsultMedia(queueMedia, ""))
	cleanups.Add("consult manager", 10*time.Second, func(context.Context) error {
		consultMgr.Close()
		return nil
	})
	var waitingStateChanged func(domain string)
	acdMgr := acd.NewManager(ctx, calls, connect, logger,
		acd.WithQueueMedia(queueMedia),
		acd.WithQueueAttemptSink(ingest.NewQueueAttemptSink(queueAttemptWriter, checkpointWriter)),
		acd.WithAssignmentSink(projector.NewAssignedSink(pushHub, logger)),
		acd.WithWaitingChangeSink(waitingChangeSinkFunc(func(domain string) {
			if waitingStateChanged != nil {
				waitingStateChanged(domain)
			}
		})),
		acd.WithMaxWaitingCallsPerDomain(cfg.ACD.MaxWaitingCallsPerDomain),
	)
	cleanups.Add("acd manager", 10*time.Second, func(context.Context) error {
		acdMgr.Close()
		return nil
	})
	configController := configsync.NewConfigController(st, logger, acdMgr, gatewayReloader)
	if err := configController.Initialize(ctx); err != nil {
		return nil, fmt.Errorf("initialize config: %w", err)
	}
	if err := b.checkpoint("config", st); err != nil {
		return nil, err
	}
	flowRegistry := ivr.NewBuiltinRegistry()
	queueService := queueservice.New(queueservice.Options{
		Store:  st.Queues(),
		Users:  st.Users(),
		Config: configController,
	})
	flowService := flowservice.New(flowservice.Options{
		Store:       st.Flows(),
		Queues:      queueService,
		Calendars:   st.Calendars(),
		CallerLists: st.CallerLists(),
		Language:    ivr.NewFlowLanguage(flowRegistry),
		Config:      configController,
	})
	flow := ivr.NewManager(ctx, calls, nodes, logger,
		ivr.WithRegistry(flowRegistry),
		ivr.WithFlowProvider(st.Flows()),
		ivr.WithActiveFlowResolver(configController),
		ivr.WithFlowSink(flowWriter),
		ivr.WithFlowRunStore(st.FlowRuns()),
		ivr.WithFlowRunSpoolDir(cdrSpoolSubdir(cfg.CDR.Writer.SpoolDir, "flow-runs")),
		ivr.WithDefaultDomain(cfg.Telephony.DefaultDomain),
		ivr.WithConnectService(connect),
		ivr.WithQueueService(acdMgr),
		ivr.WithCalendarResolver(configController),
		ivr.WithCallerListResolver(configController),
	)
	cleanups.Add("flow manager", 10*time.Second, func(context.Context) error {
		flow.Close()
		return nil
	})
	calls.SetEventSink(flow)
	calls.AddEventSink(connect)
	calls.AddEventSink(consultMgr)
	calls.AddEventSink(acdMgr)
	calls.AddEventSink(monitors)
	calls.AddEventSink(recordingMgr)
	control := tpcontrol.NewService(calls, nodes, logger, tpcontrol.ServiceOptions{
		Domains: domains,
		Connect: connect,
		Consult: consultMgr,
		UserLookup: func(ctx context.Context, id uint64) (string, bool, bool, error) {
			user, err := st.Users().GetUserByID(ctx, id)
			if errors.Is(err, store.ErrUserNotFound) {
				return "", false, false, nil
			}
			if err != nil {
				return "", false, false, err
			}
			return user.Domain, user.Enabled, true, nil
		},
	})
	dispositionService := dispositionservice.New(dispositionservice.Options{
		Store:  st.Dispositions(),
		Queues: queueService,
		Agents: calls.Devices(),
		WrapUp: control,
	})
	eventDomains := pushDomains(cfg)
	reportRepo := st.Reports()
	reportHistory := agentstate.NewStateRecorder(reportRepo, logger)
	reportService := reports.NewService(reportRepo)
	rollupWorker := reports.NewRollupWorker(reports.RollupWorkerOptions{
		Builder:  reportRepo,
		Domains:  eventDomains,
		Logger:   logger,
		Interval: time.Minute,
	})
	cdrRetention := cfg.CDR.CallRetention.Duration
	cdrPurgeInterval := cfg.CDR.CallPurgeInterval.Duration
	var retentionCDRStore retention.CDRStore
	if st.CDRBackendKind() == "clickhouse" {
		// ClickHouse facts use whole-month partition drops in the dedicated
		// clickHouseRetentionLoop below.
		cdrRetention = 0
		cdrPurgeInterval = 0
	} else if maintainer, ok := cdrBackend.(sqlCDRMaintainer); ok {
		retentionCDRStore = sqlPartitionRetention{store: st, maintainer: maintainer}
		if cdrPurgeInterval <= 0 {
			cdrPurgeInterval = 24 * time.Hour
		}
	}
	retentionMgr := retention.New(retention.Options{
		Logger:                logger,
		CDRStore:              retentionCDRStore,
		CDRRetention:          cdrRetention,
		CDRInterval:           cdrPurgeInterval,
		BatchSize:             cfg.CDR.PurgeBatchSize,
		RecordingStore:        st.Recordings(),
		RecordingRoot:         cfg.Recording.Root,
		RecordingRetention:    cfg.Recording.Retention.Duration,
		RecordingInterval:     cfg.Recording.PurgeInterval.Duration,
		AgentHistoryStore:     reportRepo,
		AgentHistoryRetention: cfg.Reports.AgentStateRetention.Duration,
		AgentHistoryInterval:  cfg.Reports.AgentStatePurgeInterval.Duration,
	})
	agentProjector := projector.NewAgentStateProjector(projector.AgentStateProjectorOptions{
		Domains: eventDomains,
		Views:   calls.Devices(),
		Users:   st.Users(),
		Sink:    newStateSinkFanout(pushHub, reportHistory),
		Logger:  logger,
	})
	agentProjector.Init(ctx)
	localAgentProjector := projector.NewLocalAgentDirectoryProjector(projector.LocalAgentDirectoryOptions{
		Domains: eventDomains,
		Views:   calls.Devices(),
		Sink:    directoryProjector,
		Logger:  logger,
	})
	localAgentProjector.Init(ctx)
	waitingProjector := projector.NewQueueWaitingProjector(projector.QueueWaitingProjectorOptions{
		Domains: eventDomains,
		Source:  acdMgr,
		Sink:    newStateSinkFanout(pushHub, directoryProjector),
		Logger:  logger,
	})
	waitingProjector.Init(ctx)
	monitorProjector := projector.NewMonitorStateProjector(projector.MonitorStateProjectorOptions{
		Domains: eventDomains,
		Source:  monitors,
		Sink:    newStateSinkFanout(pushHub, directoryProjector),
		Logger:  logger,
	})
	monitorProjector.Init(ctx)
	calls.SetStateChangedHandler(func() {
		agentProjector.NotifyRuntimeChanged()
		localAgentProjector.NotifyRuntimeChanged()
	})
	waitingStateChanged = waitingProjector.NotifyWaitingChanged
	monitorStateChanged = monitorProjector.NotifyStateChanged
	pushTickets := push.NewTicketStore(30 * time.Second)
	recovery := noderecovery.New(cfg, logger, nodes, calls, acdMgr)
	recoveryRef = recovery
	recovery.SetOwnershipCheck(leaseManager.Owned)
	gatewayReloader.SetReadyCheck(func(node string) bool {
		return recovery.NodeState(node) == noderecovery.StateReady
	})
	recovery.SetReadyHandler(gatewayReloader.NotifyNodeReady)
	api := httpapi.New(httpapi.Deps{
		Config:           cfg,
		Logger:           logger,
		Nodes:            nodes,
		Calls:            calls,
		Service:          control,
		DeviceControl:    control,
		Monitors:         monitorservice.New(monitorservice.Options{Devices: st.Devices(), Control: monitors}),
		Queues:           queueService,
		QueueStates:      acdMgr,
		QueueWaiting:     acdMgr,
		Devices:          st.Devices(),
		CDR:              cdrStore,
		Flows:            flowService,
		FlowCatalog:      flowService.Catalog,
		FlowRuns:         st.FlowRuns(),
		FSXML:            fsxml.NewFullProvider(configController, configController, configController, configController),
		ConfigController: configController,
		InboundRoutes:    st.InboundRoutes(),
		Trunks:           st.Trunks(),
		OutboundRoutes:   st.OutboundRoutes(),
		Ping: func(ctx context.Context) error {
			return st.DB().PingContext(ctx)
		},
		DomainExists:      st.DomainExists,
		Auth:              authService,
		Users:             st.Users(),
		Roles:             st.Roles(),
		Departments:       st.Departments(),
		Dispositions:      dispositionService,
		Calendars:         st.Calendars(),
		CallerLists:       st.CallerLists(),
		Audit:             st.AuditLogs(),
		Push:              pushHub,
		Tickets:           pushTickets,
		DirectoryNotifier: agentProjector,
		Console:           webassets.Assets(),
		Recordings:        st.Recordings(),
		Retention:         retentionMgr,
		ReportService:     reportService,
		NodeReady:         recovery.AllReady,
		NodeState:         recovery.NodeState,
	})
	cleanups.Add("http api", 5*time.Second, func(closeCtx context.Context) error {
		api.Close(closeCtx)
		return nil
	})
	if err := b.checkpoint("api", st); err != nil {
		return nil, err
	}

	cdrRecovery := cdrworkflow.NewRecoverer(st, cdrWriter, queueAttemptWriter, logger)
	annotationSync := &cdrworkflow.AnnotationSync{Outbox: st, Annotations: cdrStore, Lease: st, Logger: logger}
	reportReconcile := &cdrworkflow.ReportReconcile{Reconciler: st, Lease: st, Logger: logger}

	app := &App{
		cfg:                  cfg,
		logger:               logger,
		store:                st,
		nodes:                nodes,
		calls:                calls,
		flow:                 flow,
		connect:              connect,
		consult:              consultMgr,
		monitors:             monitors,
		recording:            recordingMgr,
		recordingMeta:        recordingMetaWriter,
		reportHistory:        reportHistory,
		reportService:        reportService,
		rollupWorker:         rollupWorker,
		retention:            retentionMgr,
		acdMgr:               acdMgr,
		cdrWriter:            cdrWriter,
		queueAttemptWriter:   queueAttemptWriter,
		flowWriter:           flowWriter,
		checkpointWriter:     checkpointWriter,
		cdrRecovery:          cdrRecovery,
		annotationSync:       annotationSync,
		reportReconcile:      reportReconcile,
		janitor:              janitor,
		configController:     configController,
		gatewayReloader:      gatewayReloader,
		api:                  api,
		auth:                 authService,
		callStateProjector:   callStateProjector,
		agentProjector:       agentProjector,
		localAgentProjector:  localAgentProjector,
		waitingProjector:     waitingProjector,
		monitorProjector:     monitorProjector,
		pushHub:              pushHub,
		pushTickets:          pushTickets,
		recovery:             recovery,
		registrationStore:    registrationCloser,
		directoryStoreCloser: directoryCloser,
		ownershipStoreCloser: ownershipCloser,
		directoryProjector:   directoryProjector,
		leaseManager:         leaseManager,
	}
	appRef = app
	calls.SetNodeFaultHandler(func(node, reason string) {
		recovery.TriggerRecovery(node)
	})
	recovery.SetRegistrationSync(func(ctx context.Context, node string) error {
		_, err := registration.SyncNode(ctx, nodes, calls.Devices(), logger, node, true)
		return err
	}, func(ctx context.Context, node string) {
		registration.ReconcileNode(ctx, nodes, calls.Devices(), logger, node)
	})
	app.cdrCloser = cdrCloser
	cleanups.Clear()
	return app, nil
}
