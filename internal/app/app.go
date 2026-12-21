package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/events/source"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/push"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
	"github.com/sjlit/opencc/internal/version"
	webassets "github.com/sjlit/opencc/web"
)

type App struct {
	cfg                *config.Config
	logger             *slog.Logger
	store              *store.Store
	nodes              *esl.NodeManager
	calls              *telephony.Manager
	flow               *ivr.Manager
	connect            *telephony.ConnectManager
	monitors           *telephony.MonitorManager
	recording          *telephony.RecordingManager
	recordingMeta      *recordingMetaWriter
	reportCollector    *reports.Collector
	reportService      *reports.Service
	retention          *retention.Manager
	acdMgr             acd.Manager
	cdrWriter          *cdr.Writer
	queueAttemptWriter *cdr.QueueAttemptWriter
	flowWriter         *cdr.FlowWriter
	janitor            *cdr.Janitor
	snapshots          *store.SnapshotManager
	gatewayReloader    *GatewayReloader
	api                *httpapi.Server
	auth               *auth.Service
	eventBroker        *events.MemoryBroker
	agentWatcher       *source.AgentStateWatcher
	queueWatcher       *source.QueueWaitingWatcher
	callWatcher        *source.CallStateWatcher
	monitorWatcher     *source.MonitorStateWatcher
	pushHub            *push.Hub
	pushTickets        *push.TicketStore

	loops   sync.WaitGroup
	callsWG sync.WaitGroup
}

func New(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*App, error) {
	st, err := store.OpenWithLogger(ctx, cfg.Database, logger)
	if err != nil {
		return nil, err
	}
	if err = st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err = st.FlowRuns().MarkInterrupted(ctx); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("mark interrupted flow runs: %w", err)
	}
	if interrupted, err := st.Recordings().MarkInProgressInterrupted(ctx, time.Now()); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("mark interrupted recordings: %w", err)
	} else if interrupted > 0 {
		logger.Info("marked interrupted recordings", "count", interrupted)
	}
	authService := auth.NewService(
		auth.NewTokens(
			cfg.Auth.JWT.Secret,
			cfg.Auth.JWT.Issuer,
			cfg.Auth.JWT.Audience,
			cfg.Auth.JWT.AccessTTL.Duration,
		),
		st.Users(),
		st.Sessions(),
		cfg.Auth.JWT.RefreshTTL.Duration,
	)
	if err = auth.Bootstrap(ctx, st.Users(), cfg.Auth.Bootstrap, logger); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("bootstrap auth: %w", err)
	}
	snapshots := st.SnapshotManager()
	if err = snapshots.Reload(ctx); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("load config snapshot: %w", err)
	}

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
	domainRoutes := make([]telephony.DomainRoute, 0, len(cfg.Telephony.Domains))
	for _, domain := range cfg.Telephony.Domains {
		domainRoutes = append(domainRoutes, telephony.DomainRoute{
			Name:  domain.Name,
			Nodes: domain.Nodes,
		})
	}
	domains := telephony.NewDomainRouter(cfg.Telephony.DefaultDomain, domainRoutes, allNodes)
	nodes := esl.NewNodeManager(cfg.FreeSWITCH.EventBuffer, clients...)
	cdrStore := st.CDR()
	gatewayReloader := NewGatewayReloader(nodes, logger)
	cdrWriter := cdr.NewWriter(cdrStore, logger, cdr.WriterOptions{
		QueueSize:         cfg.CDR.Writer.QueueSize,
		BatchSize:         cfg.CDR.Writer.BatchSize,
		FlushInterval:     cfg.CDR.Writer.FlushInterval.Duration,
		WriteTimeout:      cfg.CDR.Writer.WriteTimeout.Duration,
		MaxPendingRecords: cfg.CDR.Writer.MaxPendingRecords,
		MaxFlushRecords:   cfg.CDR.Writer.MaxFlushRecords,
	})
	queueAttemptWriter := cdr.NewQueueAttemptWriter(cdrStore, logger, cdr.QueueAttemptWriterOptions{
		QueueSize:         cfg.CDR.Writer.QueueSize,
		BatchSize:         cfg.CDR.Writer.BatchSize,
		FlushInterval:     cfg.CDR.Writer.FlushInterval.Duration,
		WriteTimeout:      cfg.CDR.Writer.WriteTimeout.Duration,
		MaxPendingRecords: cfg.CDR.Writer.MaxPendingRecords,
		MaxFlushRecords:   cfg.CDR.Writer.MaxFlushRecords,
	})
	flowWriter := cdr.NewFlowWriter(cdrStore, logger)
	eventBroker := events.NewMemoryBroker(8192)
	callEventSink := source.NewCallEventSink(eventBroker, logger)
	janitor := cdr.NewJanitor(cdr.JanitorOptions{
		Repository: cdrStore,
		Channels:   nodeChannels{nodes: nodes, logger: logger, timeout: 10 * time.Second},
		Logger:     logger,
		StaleAfter: cfg.CDR.StaleAfter.Duration,
		Interval:   cfg.CDR.JanitorInterval.Duration,
	})
	forceHangup := func(info telephony.CallInfo) {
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
	calls := telephony.NewManager(ctx, logger, telephony.ManagerOptions{
		PrimaryHangupGrace: cfg.Telephony.PrimaryHangupGrace.Duration,
		MaxCallDuration:    cfg.Telephony.MaxCallDuration.Duration,
		ReconcileGrace:     cfg.Telephony.ReconcileGrace.Duration,
		DefaultDomain:      cfg.Telephony.DefaultDomain,
		Sink:               newCallSinkFanout(cdr.NewSink(cdrWriter), callEventSink),
		ForceHangup:        forceHangup,
	})
	edgeConfig := telephony.EdgeConfig{
		Gateway:      cfg.Telephony.Edge.Gateway,
		Address:      cfg.Telephony.Edge.Address,
		InviteDomain: cfg.Telephony.Edge.InviteDomain,
		Headers: telephony.EdgeHeaders{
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
	connect := telephony.NewConnectManager(ctx, calls, nodes, domains, logger, telephony.WithConnectEdge(edgeConfig))
	monitors := telephony.NewMonitorManager(calls, nodes, domains, logger, telephony.WithMonitorEdge(edgeConfig))
	recordingMetaWriter := newRecordingMetaWriter(st, cfg.Recording.Root, logger)
	recordingMgr := telephony.NewRecordingManager(calls, nodes, logger, telephony.RecordingOptions{
		Enabled: cfg.Recording.Enabled,
		Root:    cfg.Recording.Root,
		OnRecording: func(key telephony.CallKey, agentLeg, recordingID string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := cdrStore.UpdateLegRecording(ctx, key.Node, agentLeg, recordingID); err != nil {
				logger.Warn("persist recording id failed",
					"call_id", key.ID, "leg_id", agentLeg, "error", err)
			}
		},
		OnStart: func(meta telephony.RecordingMeta) {
			recordingMetaWriter.Enqueue(meta, true)
		},
		OnStop: func(meta telephony.RecordingMeta) {
			recordingMetaWriter.Enqueue(meta, false)
		},
	})
	queueMedia := telephony.NewQueueMedia(nodes, logger)
	acdMgr := acd.NewManager(ctx, calls, connect, logger,
		acd.WithQueueProvider(st.Queues()),
		acd.WithQueueMedia(queueMedia),
		acd.WithQueueAttemptSink(newQueueAttemptSink(queueAttemptWriter)),
		acd.WithAssignmentSink(source.NewAssignedSink(eventBroker, logger)),
		acd.WithMaxWaitingCallsPerDomain(cfg.ACD.MaxWaitingCallsPerDomain),
	)
	// Queue definitions live only in ACD memory: seed them from the startup
	// snapshot (already loaded above). Enqueue never reads the provider.
	if snap := snapshots.Current(); snap != nil {
		if err := acdMgr.ReloadAll(ctx, snap.QueueDefinitions(), snap.Generation); err != nil {
			_ = eventBroker.Close()
			return nil, fmt.Errorf("seed acd queues: %w", err)
		}
	}
	flow := ivr.NewManager(ctx, calls, nodes, logger,
		ivr.WithFlowProvider(st.Flows()),
		ivr.WithActiveFlowResolver(snapshots),
		ivr.WithFlowSink(flowWriter),
		ivr.WithFlowRunStore(st.FlowRuns()),
		ivr.WithDefaultDomain(cfg.Telephony.DefaultDomain),
		ivr.WithConnectService(connect),
		ivr.WithQueueService(acdMgr),
	)
	calls.SetEventSink(flow)
	calls.AddEventSink(connect)
	calls.AddEventSink(acdMgr)
	calls.AddEventSink(monitors)
	calls.AddEventSink(recordingMgr)
	control := telephony.NewService(calls, nodes, logger, telephony.ServiceOptions{
		Domains: domains,
		Connect: connect,
	})
	eventDomains := pushDomains(cfg)
	reportRepo := st.Reports()
	reportCollector := reports.NewCollector(reports.CollectorOptions{
		Domains:  eventDomains,
		Views:    calls.Devices(),
		Store:    reportRepo,
		Logger:   logger,
		Interval: cfg.Reports.AgentStateSampleInterval.Duration,
	})
	reportService := reports.NewService(reportRepo)
	retentionMgr := retention.New(retention.Options{
		Logger:                logger,
		CDRStore:              cdrStore,
		CDRRetention:          cfg.CDR.CallRetention.Duration,
		CDRInterval:           cfg.CDR.CallPurgeInterval.Duration,
		BatchSize:             cfg.CDR.PurgeBatchSize,
		RecordingStore:        st.Recordings(),
		RecordingRoot:         cfg.Recording.Root,
		RecordingRetention:    cfg.Recording.Retention.Duration,
		RecordingInterval:     cfg.Recording.PurgeInterval.Duration,
		AgentHistoryStore:     reportRepo,
		AgentHistoryRetention: cfg.Reports.AgentStateRetention.Duration,
		AgentHistoryInterval:  cfg.Reports.AgentStatePurgeInterval.Duration,
	})
	agentWatcher := source.NewAgentStateWatcher(source.AgentStateWatcherOptions{
		Domains:   eventDomains,
		Views:     calls.Devices(),
		Users:     st.Users(),
		Publisher: eventBroker,
		Logger:    logger,
	})
	agentWatcher.Init(ctx)
	queueWatcher := source.NewQueueWaitingWatcher(source.QueueWaitingWatcherOptions{
		Domains:   eventDomains,
		Source:    acdMgr,
		Publisher: eventBroker,
		Logger:    logger,
	})
	queueWatcher.Init(ctx)
	callWatcher := source.NewCallStateWatcher(source.CallStateWatcherOptions{
		Domains:   eventDomains,
		Source:    calls,
		Publisher: eventBroker,
		Logger:    logger,
	})
	callWatcher.Init(ctx)
	monitorWatcher := source.NewMonitorStateWatcher(source.MonitorStateWatcherOptions{
		Domains:   eventDomains,
		Source:    monitors,
		Publisher: eventBroker,
		Logger:    logger,
	})
	monitorWatcher.Init(ctx)
	pushHub := push.NewHub(push.HubOptions{
		Broker: eventBroker,
		Logger: logger,
	})
	pushHub.RegisterSnapshot(events.TypeDeviceState, agentSnapshotProvider{watcher: agentWatcher})
	pushHub.RegisterSnapshot(events.TypeQueueWaiting, queueWaitingSnapshotProvider{watcher: queueWatcher})
	pushHub.RegisterSnapshot(events.TypeCallState, push.SnapshotProviderFunc(func(_ context.Context, domain, _ string, filter events.Filter) (push.Snapshot, error) {
		items, revision := callWatcher.Snapshot(domain, filter)
		return push.Snapshot{Items: items, Revision: revision}, nil
	}))
	pushHub.RegisterSnapshot(events.TypeMonitorState, push.SnapshotProviderFunc(func(_ context.Context, domain, _ string, filter events.Filter) (push.Snapshot, error) {
		items, revision := monitorWatcher.Snapshot(domain, filter)
		return push.Snapshot{Items: items, Revision: revision}, nil
	}))
	pushTickets := push.NewTicketStore(30 * time.Second)
	api := httpapi.New(httpapi.Deps{
		Config:          cfg,
		Logger:          logger,
		Nodes:           nodes,
		Calls:           calls,
		Service:         control,
		DeviceControl:   control,
		Monitors:        monitors,
		Queues:          st.Queues(),
		ACD:             acdMgr,
		QueueStates:     acdMgr,
		QueueWaiting:    acdMgr,
		Devices:         st.Devices(),
		CDR:             cdrStore,
		Flows:           st.Flows(),
		FlowRuns:        st.FlowRuns(),
		FSXML:           fsxml.NewFullProvider(snapshots, snapshots, snapshots, snapshots),
		ConfigSnapshot:  snapshots,
		GatewayReloader: gatewayReloader,
		InboundRoutes:   st.InboundRoutes(),
		Trunks:          st.Trunks(),
		OutboundRoutes:  st.OutboundRoutes(),
		Store:           st,
		Auth:            authService,
		Users:           st.Users(),
		Audit:           st.AuditLogs(),
		Push:            pushHub,
		Tickets:         pushTickets,
		Console:         webassets.Assets(),
		Recordings:      st.Recordings(),
		Retention:       retentionMgr,
		ReportService:   reportService,
	})

	app := &App{
		cfg:                cfg,
		logger:             logger,
		store:              st,
		nodes:              nodes,
		calls:              calls,
		flow:               flow,
		connect:            connect,
		monitors:           monitors,
		recording:          recordingMgr,
		recordingMeta:      recordingMetaWriter,
		reportCollector:    reportCollector,
		reportService:      reportService,
		retention:          retentionMgr,
		acdMgr:             acdMgr,
		cdrWriter:          cdrWriter,
		queueAttemptWriter: queueAttemptWriter,
		flowWriter:         flowWriter,
		janitor:            janitor,
		snapshots:          snapshots,
		gatewayReloader:    gatewayReloader,
		api:                api,
		auth:               authService,
		eventBroker:        eventBroker,
		agentWatcher:       agentWatcher,
		queueWatcher:       queueWatcher,
		callWatcher:        callWatcher,
		monitorWatcher:     monitorWatcher,
		pushHub:            pushHub,
		pushTickets:        pushTickets,
	}
	// A failed config snapshot reload may have missed derived state (gateway
	// configuration and ACD queue definitions). Re-apply it once the snapshot
	// retry loop succeeds. The callback receives the snapshot that was active
	// when the failure window began, so deletions are not lost if recovery is
	// delayed by another successful reload.
	snapshots.SetLogger(logger)
	snapshots.SetOnRecover(app.recoverConfig)
	return app, nil
}

func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if a.cdrWriter != nil {
		a.cdrWriter.Start()
	}
	if a.queueAttemptWriter != nil {
		a.queueAttemptWriter.Start()
	}
	if a.flowWriter != nil {
		a.flowWriter.Start()
	}
	if a.recordingMeta != nil {
		go a.recordingMeta.Run()
	}
	if a.reportCollector != nil {
		a.runLoop(func() { a.reportCollector.Run(runCtx) })
	}
	if a.retention != nil {
		a.runLoop(func() { a.retention.Run(runCtx) })
	}
	if a.pushHub != nil {
		if err := a.pushHub.Start(runCtx); err != nil {
			cancel()
			a.close()
			return fmt.Errorf("start push hub: %w", err)
		}
	}
	if a.agentWatcher != nil {
		watcher := a.agentWatcher
		a.runLoop(func() { watcher.Run(runCtx) })
	}
	if a.queueWatcher != nil {
		watcher := a.queueWatcher
		a.runLoop(func() { watcher.Run(runCtx) })
	}
	if a.callWatcher != nil {
		watcher := a.callWatcher
		a.runLoop(func() { watcher.Run(runCtx) })
	}
	if a.monitorWatcher != nil {
		watcher := a.monitorWatcher
		a.runLoop(func() { watcher.Run(runCtx) })
	}
	if a.nodes != nil {
		if err := a.nodes.Start(runCtx); err != nil {
			cancel()
			a.close()
			return fmt.Errorf("start esl nodes: %w", err)
		}
	}
	if a.calls != nil && a.nodes != nil {
		a.callsWG.Add(1)
		go func() {
			defer a.callsWG.Done()
			a.calls.Run(runCtx, a.nodes.Events())
		}()
		a.runLoop(func() { a.reconcileLoop(runCtx) })
	}
	if a.janitor != nil {
		a.runLoop(func() { a.janitor.Run(runCtx) })
	}
	if a.store != nil && a.cfg.CDR.FlowRunPurgeInterval.Duration > 0 {
		a.runLoop(func() { a.flowRunPurgeLoop(runCtx) })
	}
	if a.monitors != nil {
		a.runLoop(func() { a.monitors.Run(runCtx) })
	}
	if a.calls != nil && a.nodes != nil {
		a.runLoop(func() { a.registrationSyncLoop(runCtx) })
	}
	if a.gatewayReloader != nil {
		a.runLoop(func() { a.gatewayReloader.Run(runCtx) })
	}
	if a.snapshots != nil {
		a.runLoop(func() { a.snapshots.RetryLoop(runCtx) })
	}
	if a.auth != nil {
		a.runLoop(func() { a.sessionJanitor(runCtx) })
	}

	srv := &http.Server{
		Addr:              a.cfg.HTTP.Addr,
		Handler:           a.api.Handler(),
		ReadTimeout:       a.cfg.HTTP.ReadTimeout.Duration,
		ReadHeaderTimeout: a.cfg.HTTP.ReadHeaderTimeout.Duration,
		WriteTimeout:      a.cfg.HTTP.WriteTimeout.Duration,
		IdleTimeout:       a.cfg.HTTP.IdleTimeout.Duration,
		MaxHeaderBytes:    1 << 20,
	}

	ln, err := net.Listen("tcp", a.cfg.HTTP.Addr)
	if err != nil {
		cancel()
		a.close()
		return fmt.Errorf("listen %s: %w", a.cfg.HTTP.Addr, err)
	}
	a.logger.Info("opencc starting", "addr", a.cfg.HTTP.Addr, "version", version.String())

	errCh := make(chan error, 1)
	go func() {
		serveErr := srv.Serve(ln)
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		a.logger.Info("opencc shutting down")
		cancel()
	case serveErr := <-errCh:
		cancel()
		if serveErr != nil {
			a.close()
			return serveErr
		}
	}

	// Close push clients first: hijacked WebSocket connections are not
	// waited on by http.Server.Shutdown, and their handlers must exit before
	// shutdown can complete.
	if a.pushHub != nil {
		a.pushHub.Close()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), a.cfg.HTTP.ShutdownTimeout.Duration)
	defer shutdownCancel()
	if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
		a.logger.Warn("http shutdown failed", "error", shutdownErr)
		// Force-close remaining connections so no handler can still enqueue
		// audit entries while the server shuts down.
		if closeErr := srv.Close(); closeErr != nil {
			a.logger.Warn("http force close failed", "error", closeErr)
		}
	}
	a.close()
	return nil
}

// runLoop starts a periodic background loop tracked for shutdown.
func (a *App) runLoop(fn func()) {
	a.loops.Add(1)
	go func() {
		defer a.loops.Done()
		fn()
	}()
}

// waitTimeout waits for a WaitGroup but never blocks shutdown forever.
func waitTimeout(wg *sync.WaitGroup, timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// flowRunPurgeLoop removes finished flow runs older than the configured
// retention window. The interval and retention of zero disable it.
func (a *App) flowRunPurgeLoop(ctx context.Context) {
	interval := a.cfg.CDR.FlowRunPurgeInterval.Duration
	retention := a.cfg.CDR.FlowRunRetention.Duration
	if interval <= 0 || retention <= 0 || a.store == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	purge := func() {
		cutoff := time.Now().Add(-retention)
		purgeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		deleted, err := a.store.FlowRuns().PurgeBefore(purgeCtx, cutoff)
		if err != nil {
			a.logger.Warn("flow run purge failed", "error", err)
			return
		}
		if deleted > 0 {
			a.logger.Info("flow runs purged", "runs", deleted, "before", cutoff)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			purge()
		}
	}
}

// sessionJanitor deletes expired and long-revoked auth sessions off the
// credential path. Login and refresh no longer run table cleanup.
func (a *App) sessionJanitor(ctx context.Context) {
	const (
		interval  = 10 * time.Minute
		retention = 24 * time.Hour
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := a.auth.CleanupSessions(cleanupCtx, time.Now().Add(-retention)); err != nil {
				a.logger.Warn("auth session cleanup failed", "error", err)
			}
			cancel()
		}
	}
}

// recoverConfig re-applies state derived from the configuration snapshot after
// a failed reload eventually succeeds. The write already committed; without
// this, FreeSWITCH gateways and ACD queues would keep the pre-failure state.
// base is the snapshot captured when the failure window began; current is the
// new snapshot. A nil base means no earlier snapshot was available, so only
// current objects need to be reloaded.
func (a *App) recoverConfig(base, current *store.ConfigSnapshot) {
	if a == nil || current == nil {
		return
	}

	if a.gatewayReloader != nil {
		if base != nil {
			currentGateways := make(map[string]struct{})
			for _, trunk := range current.ListGateways() {
				currentGateways[trunk.Profile+"\x00"+trunk.GatewayName] = struct{}{}
			}
			for _, trunk := range base.ListGateways() {
				if _, ok := currentGateways[trunk.Profile+"\x00"+trunk.GatewayName]; !ok {
					a.gatewayReloader.RequestKillGateway(trunk.Profile, trunk.GatewayName)
				}
			}
		}
		for _, profile := range current.GatewayProfiles() {
			a.gatewayReloader.RequestGateway(profile)
		}
	}

	if a.acdMgr != nil {
		// Full replace from the recovered snapshot: queues deleted by the
		// write whose reload failed disappear from ACD memory, and the
		// snapshot generation guards against stale reapplications.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.acdMgr.ReloadAll(ctx, current.QueueDefinitions(), current.Generation); err != nil {
			a.logger.Warn("queue reload after snapshot recovery failed", "error", err)
		}
	}
}

func (a *App) reconcileLoop(ctx context.Context) {
	interval := a.cfg.Telephony.ReconcileInterval.Duration
	if interval <= 0 {
		return
	}
	a.reconcileOnce(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reconcileOnce(ctx)
		}
	}
}

func (a *App) reconcileOnce(ctx context.Context) {
	for _, stats := range a.nodes.Stats() {
		if !stats.Connected {
			continue
		}
		client, ok := a.nodes.Get(stats.Name)
		if !ok {
			continue
		}
		queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		channels, err := client.Channels(queryCtx)
		cancel()
		if err != nil {
			a.logger.Warn("reconcile channel listing failed", "node", stats.Name, "error", err)
			continue
		}
		live := make(map[string]struct{}, len(channels))
		for _, channel := range channels {
			live[channel.UUID] = struct{}{}
		}
		if removed := a.calls.ReconcileNode(stats.Name, live); removed > 0 {
			a.logger.Info("reconciled calls", "node", stats.Name, "calls", removed)
		}
	}
}

func (a *App) close() {
	// Stop accepting new gateway reload work before loops are drained. Timers
	// created by retries check this flag before enqueueing.
	if a.gatewayReloader != nil {
		a.gatewayReloader.Close()
	}
	// Periodic loops observe runCtx cancellation; wait briefly so they do not
	// touch dependencies that are about to close.
	waitTimeout(&a.loops, 5*time.Second)
	if a.pushHub != nil {
		a.pushHub.Close()
	}

	if a.monitors != nil {
		a.monitors.Close()
	}
	if a.recording != nil {
		a.recording.Close()
	}
	if a.recordingMeta != nil {
		metaCtx, metaCancel := context.WithTimeout(context.Background(), 15*time.Second)
		a.recordingMeta.Close(metaCtx)
		metaCancel()
	}
	if a.flow != nil {
		a.flow.Close()
	}
	if a.acdMgr != nil {
		a.acdMgr.Close()
	}
	if a.connect != nil {
		a.connect.Close()
	}

	// Calls must close while the ESL nodes are still connected so
	// forceHangup can actually kill the FreeSWITCH channels. Manager.Close
	// waits for its call actors and force-hangup goroutines.
	waitTimeout(&a.callsWG, 10*time.Second)
	if a.calls != nil {
		a.calls.Close()
	}
	if a.nodes != nil {
		a.nodes.Close()
	}
	// All telephony/ACD producers are stopped now; close the event broker
	// before the database and HTTP audit writers.
	if a.eventBroker != nil {
		_ = a.eventBroker.Close()
	}

	// Stop audit writes before the database is closed.
	if a.api != nil {
		auditCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		a.api.Close(auditCtx)
		cancel()
	}
	if a.flowWriter != nil {
		flushCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := a.flowWriter.Close(flushCtx); err != nil {
			a.logger.Warn("flow cdr flush failed", "error", err)
		}
		cancel()
	}
	if a.queueAttemptWriter != nil {
		flushCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := a.queueAttemptWriter.Close(flushCtx); err != nil {
			a.logger.Warn("queue attempt cdr flush failed", "error", err)
		}
		cancel()
	}
	if a.cdrWriter != nil {
		flushCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := a.cdrWriter.Close(flushCtx); err != nil {
			a.logger.Warn("cdr flush failed", "error", err)
		}
		cancel()
	}
	if a.store != nil {
		_ = a.store.Close()
	}
}
