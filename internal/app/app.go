package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
	"github.com/sjlit/opencc/internal/version"
)

type App struct {
	cfg             *config.Config
	logger          *slog.Logger
	store           *store.Store
	nodes           *esl.NodeManager
	calls           *telephony.Manager
	flow            *ivr.Manager
	connect         *telephony.ConnectManager
	monitors        *telephony.MonitorManager
	acdMgr          acd.Manager
	cdrWriter       *cdr.Writer
	flowWriter      *cdr.FlowWriter
	janitor         *cdr.Janitor
	snapshots       *store.SnapshotManager
	gatewayReloader *GatewayReloader
	api             *httpapi.Server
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
		if node.Disabled {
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
	cdrWriter := cdr.NewWriter(cdrStore, logger)
	flowWriter := cdr.NewFlowWriter(cdrStore, logger)
	janitor := cdr.NewJanitor(cdr.JanitorOptions{
		Repository: cdrStore,
		Channels:   nodeChannels{nodes: nodes, logger: logger, timeout: 10 * time.Second},
		Logger:     logger,
		StaleAfter: cfg.CDR.StaleAfter.Duration,
		Interval:   cfg.CDR.JanitorInterval.Duration,
	})
	forceHangup := func(info telephony.CallInfo) {
		hasForceClose := false
		for _, leg := range info.LegDetails {
			if leg.ForceClose {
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
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, leg := range info.LegDetails {
				if !leg.ForceClose {
					continue
				}
				if err := node.Hangup(ctx, leg.ID, "RECOVERY_ON_TIMER_EXPIRE"); err != nil {
					logger.Warn("force hangup failed",
						"node", info.Node,
						"call_id", info.ID,
						"leg", leg.ID,
						"error", err,
					)
				}
			}
		}()
	}
	calls := telephony.NewManager(ctx, logger, telephony.ManagerOptions{
		PrimaryHangupGrace: cfg.Telephony.PrimaryHangupGrace.Duration,
		MaxCallDuration:    cfg.Telephony.MaxCallDuration.Duration,
		ReconcileGrace:     cfg.Telephony.ReconcileGrace.Duration,
		DefaultDomain:      cfg.Telephony.DefaultDomain,
		Sink:               cdr.NewSink(cdrWriter),
		ForceHangup:        forceHangup,
	})
	connect := telephony.NewConnectManager(ctx, calls, nodes, domains, logger)
	monitors := telephony.NewMonitorManager(calls, nodes, domains, logger)
	queueMedia := telephony.NewQueueMedia(nodes, logger)
	acdMgr := acd.NewManager(ctx, calls, connect, logger,
		acd.WithQueueProvider(st.Queues()),
		acd.WithQueueMedia(queueMedia),
	)
	flow := ivr.NewManager(ctx, calls, nodes, logger,
		ivr.WithFlowProvider(st.Flows()),
		ivr.WithFlowSink(flowWriter),
		ivr.WithDefaultDomain(cfg.Telephony.DefaultDomain),
		ivr.WithConnectService(connect),
		ivr.WithQueueService(acdMgr),
	)
	calls.SetEventSink(flow)
	calls.AddEventSink(connect)
	calls.AddEventSink(acdMgr)
	calls.AddEventSink(monitors)
	control := telephony.NewService(calls, nodes, logger, telephony.ServiceOptions{
		Domains: domains,
		Connect: connect,
	})
	api := httpapi.New(httpapi.Deps{
		Config:          cfg,
		Logger:          logger,
		Nodes:           nodes,
		Calls:           calls,
		Service:         control,
		Extensions:      control,
		Monitors:        monitors,
		Queues:          st.Queues(),
		ACD:             acdMgr,
		QueueStates:     acdMgr,
		Devices:         st.Devices(),
		CDR:             cdrStore,
		Flows:           st.Flows(),
		FlowCache:       flow,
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
	})

	return &App{
		cfg:             cfg,
		logger:          logger,
		store:           st,
		nodes:           nodes,
		calls:           calls,
		flow:            flow,
		connect:         connect,
		monitors:        monitors,
		acdMgr:          acdMgr,
		cdrWriter:       cdrWriter,
		flowWriter:      flowWriter,
		janitor:         janitor,
		snapshots:       snapshots,
		gatewayReloader: gatewayReloader,
		api:             api,
	}, nil
}

func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if a.cdrWriter != nil {
		a.cdrWriter.Start()
	}
	if a.flowWriter != nil {
		a.flowWriter.Start()
	}
	if a.nodes != nil {
		if err := a.nodes.Start(runCtx); err != nil {
			a.close()
			return fmt.Errorf("start esl nodes: %w", err)
		}
	}
	if a.calls != nil && a.nodes != nil {
		go a.calls.Run(runCtx, a.nodes.Events())
		go a.reconcileLoop(runCtx)
	}
	if a.janitor != nil {
		go a.janitor.Run(runCtx)
	}
	if a.monitors != nil {
		go a.monitors.Run(runCtx)
	}
	if a.calls != nil && a.nodes != nil {
		go a.syncRegistrations(runCtx)
	}
	if a.gatewayReloader != nil {
		go a.gatewayReloader.Run(runCtx)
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
	case serveErr := <-errCh:
		if serveErr != nil {
			a.close()
			return serveErr
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), a.cfg.HTTP.ShutdownTimeout.Duration)
	defer shutdownCancel()
	if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
		a.logger.Warn("http shutdown failed", "error", shutdownErr)
	}
	a.close()
	return nil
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
	if a.api != nil {
		a.api.Close()
	}
	// Stop flow actors before event ingestion and call actors, then drain
	// call actors, and finally close the database. CDR flushing in later
	// stages relies on this order.
	if a.flow != nil {
		a.flow.Close()
	}
	if a.acdMgr != nil {
		a.acdMgr.Close()
	}
	if a.connect != nil {
		a.connect.Close()
	}
	if a.nodes != nil {
		a.nodes.Close()
	}
	if a.calls != nil {
		a.calls.Close()
	}
	if a.flowWriter != nil {
		flushCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := a.flowWriter.Close(flushCtx); err != nil {
			a.logger.Warn("flow cdr flush failed", "error", err)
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
