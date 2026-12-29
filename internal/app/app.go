package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/agentstate"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/cdr/pipeline"
	cdrworkflow "github.com/sjlit/opencc/internal/cdr/workflow"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configsync"
	"github.com/sjlit/opencc/internal/directory"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/gatewayreload"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/lease"
	"github.com/sjlit/opencc/internal/lifecycle"
	"github.com/sjlit/opencc/internal/noderecovery"
	"github.com/sjlit/opencc/internal/push"
	projector "github.com/sjlit/opencc/internal/realtime/projector"
	recordingmeta "github.com/sjlit/opencc/internal/recording/meta"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/spool"
	"github.com/sjlit/opencc/internal/store"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpmonitor "github.com/sjlit/opencc/internal/telephony/monitor"
	tprecording "github.com/sjlit/opencc/internal/telephony/recording"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	"github.com/sjlit/opencc/internal/tenant"
	"github.com/sjlit/opencc/internal/timebase"
	"github.com/sjlit/opencc/internal/version"
)

type App struct {
	cfg                  *config.Config
	logger               *slog.Logger
	store                *store.Store
	nodes                *esl.NodeManager
	calls                *tpruntime.Manager
	flow                 *ivr.Manager
	connect              *tpcontrol.ConnectManager
	consult              *tpcontrol.ConsultManager
	monitors             *tpmonitor.MonitorManager
	recording            *tprecording.Manager
	recordingMeta        *recordingmeta.Writer
	reportHistory        *agentstate.StateRecorder
	reportService        *reports.Service
	rollupWorker         *reports.RollupWorker
	retention            *retention.Manager
	acdMgr               acd.Manager
	cdrWriter            *pipeline.Writer
	queueAttemptWriter   *pipeline.QueueAttemptWriter
	flowWriter           *pipeline.FlowWriter
	checkpointWriter     *pipeline.CheckpointWriter
	cdrRecovery          *cdrworkflow.Recoverer
	annotationSync       *cdrworkflow.AnnotationSync
	reportReconcile      *cdrworkflow.ReportReconcile
	janitor              *pipeline.Janitor
	configController     *configsync.ConfigController
	gatewayReloader      *gatewayreload.GatewayReloader
	api                  *httpapi.Server
	auth                 *auth.Service
	callStateProjector   *projector.CallStateProjector
	agentProjector       *projector.AgentStateProjector
	localAgentProjector  *projector.LocalAgentDirectoryProjector
	waitingProjector     *projector.QueueWaitingProjector
	monitorProjector     *projector.MonitorStateProjector
	pushHub              *push.Hub
	pushTickets          *push.TicketStore
	recovery             *noderecovery.NodeRecovery
	registrationStore    io.Closer
	directoryStoreCloser io.Closer
	ownershipStoreCloser io.Closer
	cdrCloser            io.Closer
	directoryProjector   *directory.DirectoryProjector
	leaseManager         *lease.NodeLeaseManager

	loops   lifecycle.LoopGroup
	callsWG lifecycle.LoopGroup

	closeOnce        sync.Once
	pushHubCloseOnce sync.Once
}

func configuredDomainNames(cfg *config.Config) []string {
	if cfg == nil {
		return []string{tenant.Default}
	}
	seen := map[string]struct{}{}
	result := make([]string, 0, len(cfg.Telephony.Domains)+3)
	add := func(raw string) {
		name := tenant.Normalize(raw)
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		result = append(result, name)
	}
	add(cfg.Telephony.DefaultDomain)
	for _, item := range cfg.Telephony.Domains {
		add(item.Name)
	}
	if cfg.Auth.Bootstrap.Domain != "" {
		add(cfg.Auth.Bootstrap.Domain)
	}
	return result
}

// cdrSpoolSubdir keeps an explicitly empty spool_dir disabled instead of
// turning it into a relative directory in the process working directory.
func cdrSpoolSubdir(base, kind string) string {
	if strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, kind)
}

// validateSpoolDirs fails startup when a configured spool directory cannot be
// created or written. A silently disabled spool would turn durable facts into
// best-effort ones without any operator-visible signal.
func validateSpoolDirs(base string) error {
	for _, kind := range []string{"calls", "queue-attempts", "flows", "flow-runs"} {
		if err := spool.ValidateDir(cdrSpoolSubdir(base, kind)); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if err := a.start(runCtx); err != nil {
		cancel()
		a.close()
		return err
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
	a.closePushHub()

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

// start launches writers, projectors, ESL event processing and periodic
// maintenance loops in the order required by recovery and ownership.
func (a *App) start(runCtx context.Context) error {
	if a.checkpointWriter != nil {
		a.checkpointWriter.Start()
	}
	if a.cdrWriter != nil {
		a.cdrWriter.Start()
	}
	if a.queueAttemptWriter != nil {
		a.queueAttemptWriter.Start()
	}
	if a.flowWriter != nil {
		a.flowWriter.Start()
	}
	if a.store != nil {
		if a.leaseManager != nil {
			a.leaseManager.RunOnce(runCtx)
			for _, node := range a.cfg.FreeSWITCH.Nodes {
				if !node.IsEnabled() || !a.leaseManager.Owned(node.Name) {
					continue
				}
				if err := cdrworkflow.RecoverNode(runCtx, a.store, a.cdrWriter, a.queueAttemptWriter, node.Name, timebase.Now(), a.logger); err != nil {
					a.logger.Warn("recover cdr checkpoints failed", "node", node.Name, "error", err)
				}
			}
		} else {
			for _, node := range a.cfg.FreeSWITCH.Nodes {
				if !node.IsEnabled() {
					continue
				}
				if err := cdrworkflow.RecoverNode(runCtx, a.store, a.cdrWriter, a.queueAttemptWriter, node.Name, timebase.Now(), a.logger); err != nil {
					a.logger.Warn("recover cdr checkpoints failed", "node", node.Name, "error", err)
				}
			}
		}
		if a.cdrRecovery != nil {
			a.loops.Go(func() { a.cdrRecovery.Run(runCtx) })
		}
	}
	if a.recordingMeta != nil {
		go a.recordingMeta.Run()
	}
	if a.reportHistory != nil {
		a.loops.Go(func() { a.reportHistory.Run(runCtx) })
	}
	if a.rollupWorker != nil {
		a.loops.Go(func() { a.rollupWorker.Run(runCtx) })
	}
	if a.retention != nil {
		a.loops.Go(func() { a.retention.Run(runCtx) })
	}
	if a.pushHub != nil {
		if err := a.pushHub.Start(runCtx); err != nil {
			return fmt.Errorf("start push hub: %w", err)
		}
	}
	if a.directoryProjector != nil {
		projector := a.directoryProjector
		a.loops.Go(func() { projector.Run(runCtx) })
	}
	if a.callStateProjector != nil {
		projector := a.callStateProjector
		a.loops.Go(func() { projector.Run(runCtx) })
	}
	if a.agentProjector != nil {
		projector := a.agentProjector
		a.loops.Go(func() { projector.Run(runCtx) })
	}
	if a.localAgentProjector != nil {
		projector := a.localAgentProjector
		a.loops.Go(func() { projector.Run(runCtx) })
	}
	if a.waitingProjector != nil {
		projector := a.waitingProjector
		a.loops.Go(func() { projector.Run(runCtx) })
	}
	if a.monitorProjector != nil {
		projector := a.monitorProjector
		a.loops.Go(func() { projector.Run(runCtx) })
	}
	if a.leaseManager != nil {
		manager := a.leaseManager
		a.loops.Go(func() { manager.Run(runCtx) })
	}
	if a.nodes != nil {
		if err := a.nodes.Start(runCtx); err != nil {
			return fmt.Errorf("start esl nodes: %w", err)
		}
	}
	if a.calls != nil && a.nodes != nil {
		a.callsWG.Go(func() {
			a.calls.Run(runCtx, a.nodes.Events())
		})
	}
	if a.janitor != nil {
		a.loops.Go(func() { a.janitor.Run(runCtx) })
	}
	if a.store != nil && a.cfg.CDR.FlowRunPurgeInterval.Duration > 0 {
		a.loops.Go(func() { a.flowRunPurgeLoop(runCtx) })
	}
	if a.store != nil && a.store.CDRBackendKind() == "clickhouse" && a.cfg.ClickHouse.RetentionYears > 0 {
		a.loops.Go(func() { a.clickHouseRetentionLoop(runCtx) })
	}
	if a.store != nil && a.store.CDRBackendKind() == "sql" {
		a.loops.Go(func() { a.sqlCDRPartitionLoop(runCtx) })
	}
	if a.store != nil && a.store.CDRBackendKind() == "clickhouse" {
		if a.annotationSync != nil {
			a.loops.Go(func() { a.annotationSync.Run(runCtx) })
		}
		if a.reportReconcile != nil {
			a.loops.Go(func() { a.reportReconcile.Run(runCtx) })
		}
	}
	if a.monitors != nil {
		a.loops.Go(func() { a.monitors.Run(runCtx) })
	}
	if a.recovery != nil {
		a.loops.Go(func() { a.recovery.Run(runCtx) })
	}
	if a.gatewayReloader != nil {
		a.loops.Go(func() { a.gatewayReloader.Run(runCtx) })
	}
	if a.configController != nil {
		a.loops.Go(func() { a.configController.Run(runCtx) })
	}
	if a.auth != nil {
		a.loops.Go(func() { a.sessionJanitor(runCtx) })
	}

	return nil
}
