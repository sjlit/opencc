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
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/agentstate"
	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/cdr/pipeline"
	cdrworkflow "github.com/sjlit/opencc/internal/cdr/workflow"
	"github.com/sjlit/opencc/internal/clickhouse"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configsync"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/events/source"
	"github.com/sjlit/opencc/internal/gatewayreload"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/noderecovery"
	"github.com/sjlit/opencc/internal/push"
	recordingmeta "github.com/sjlit/opencc/internal/recording/meta"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/spool"
	"github.com/sjlit/opencc/internal/state"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
	"github.com/sjlit/opencc/internal/timebase"
	"github.com/sjlit/opencc/internal/version"
)

type App struct {
	cfg                  *config.Config
	logger               *slog.Logger
	store                *store.Store
	nodes                *esl.NodeManager
	calls                *telephony.Manager
	flow                 *ivr.Manager
	connect              *telephony.ConnectManager
	monitors             *telephony.MonitorManager
	recording            *telephony.RecordingManager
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
	callStateProjector   *source.CallStateProjector
	agentProjector       *source.AgentStateProjector
	localAgentProjector  *source.LocalAgentDirectoryProjector
	waitingProjector     *source.QueueWaitingProjector
	monitorProjector     *source.MonitorStateProjector
	pushHub              *push.Hub
	pushTickets          *push.TicketStore
	recovery             *noderecovery.NodeRecovery
	registrationStore    io.Closer
	directoryStoreCloser io.Closer
	ownershipStoreCloser io.Closer
	cdrCloser            io.Closer
	directoryProjector   *state.DirectoryProjector
	leaseManager         *state.NodeLeaseManager

	loops     sync.WaitGroup
	callsWG   sync.WaitGroup
	closeOnce sync.Once
}

func configuredDomainNames(cfg *config.Config) []string {
	if cfg == nil {
		return []string{tenantdomain.Default}
	}
	seen := map[string]struct{}{}
	result := make([]string, 0, len(cfg.Telephony.Domains)+3)
	add := func(raw string) {
		name := tenantdomain.Normalize(raw)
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
			a.runLoop(func() { a.cdrRecovery.Run(runCtx) })
		}
	}
	if a.recordingMeta != nil {
		go a.recordingMeta.Run()
	}
	if a.reportHistory != nil {
		a.runLoop(func() { a.reportHistory.Run(runCtx) })
	}
	if a.rollupWorker != nil {
		a.runLoop(func() { a.rollupWorker.Run(runCtx) })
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
	if a.directoryProjector != nil {
		projector := a.directoryProjector
		a.runLoop(func() { projector.Run(runCtx) })
	}
	if a.callStateProjector != nil {
		projector := a.callStateProjector
		a.runLoop(func() { projector.Run(runCtx) })
	}
	if a.agentProjector != nil {
		projector := a.agentProjector
		a.runLoop(func() { projector.Run(runCtx) })
	}
	if a.localAgentProjector != nil {
		projector := a.localAgentProjector
		a.runLoop(func() { projector.Run(runCtx) })
	}
	if a.waitingProjector != nil {
		projector := a.waitingProjector
		a.runLoop(func() { projector.Run(runCtx) })
	}
	if a.monitorProjector != nil {
		projector := a.monitorProjector
		a.runLoop(func() { projector.Run(runCtx) })
	}
	if a.leaseManager != nil {
		manager := a.leaseManager
		a.runLoop(func() { manager.Run(runCtx) })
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
	}
	if a.janitor != nil {
		a.runLoop(func() { a.janitor.Run(runCtx) })
	}
	if a.store != nil && a.cfg.CDR.FlowRunPurgeInterval.Duration > 0 {
		a.runLoop(func() { a.flowRunPurgeLoop(runCtx) })
	}
	if a.store != nil && a.store.CDRBackendKind() == "clickhouse" && a.cfg.ClickHouse.RetentionYears > 0 {
		a.runLoop(func() { a.clickHouseRetentionLoop(runCtx) })
	}
	if a.store != nil && a.store.CDRBackendKind() == "sql" {
		a.runLoop(func() { a.sqlCDRPartitionLoop(runCtx) })
	}
	if a.store != nil && a.store.CDRBackendKind() == "clickhouse" {
		if a.annotationSync != nil {
			a.runLoop(func() { a.annotationSync.Run(runCtx) })
		}
		if a.reportReconcile != nil {
			a.runLoop(func() { a.reportReconcile.Run(runCtx) })
		}
	}
	if a.monitors != nil {
		a.runLoop(func() { a.monitors.Run(runCtx) })
	}
	if a.recovery != nil {
		a.runLoop(func() { a.recovery.Run(runCtx) })
	}
	if a.gatewayReloader != nil {
		a.runLoop(func() { a.gatewayReloader.Run(runCtx) })
	}
	if a.configController != nil {
		a.runLoop(func() { a.configController.Run(runCtx) })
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

type sqlCDRMaintainer interface {
	EnsurePartitions(ctx context.Context, now time.Time) error
	DropExpiredPartitions(ctx context.Context, cutoff time.Time) (int64, error)
}

type clickHousePartitionMaintainer interface {
	DropExpiredPartitions(
		ctx context.Context, now time.Time, years int, grace time.Duration,
	) ([]clickhouse.DroppedPartition, error)
}

type sqlPartitionRetention struct {
	store      *store.Store
	maintainer sqlCDRMaintainer
}

func (r sqlPartitionRetention) PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error) {
	if r.store == nil || r.maintainer == nil || node != "" {
		return 0, nil
	}
	var dropped int64
	err := r.store.WithMaintenanceLease(ctx, "cdr-retention", func() error {
		var dropErr error
		dropped, dropErr = r.maintainer.DropExpiredPartitions(ctx, cutoff)
		if dropErr != nil {
			return dropErr
		}
		return r.store.PurgeCDRReportStateBefore(ctx, cutoff)
	})
	return dropped, err
}

// sqlCDRPartitionLoop keeps future monthly SQL partitions available and
// drops expired whole-month partitions after the mandatory retention window.
func (a *App) sqlCDRPartitionLoop(ctx context.Context) {
	if a.store == nil || a.store.CDRBackendKind() != "sql" {
		return
	}
	maintainer, ok := a.store.CDR().(sqlCDRMaintainer)
	if !ok {
		return
	}
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		err := a.store.WithMaintenanceLease(runCtx, "cdr-retention", func() error {
			if err := maintainer.EnsurePartitions(runCtx, timebase.Now()); err != nil {
				return fmt.Errorf("ensure sql cdr partitions: %w", err)
			}
			cutoff := timebase.Now().Add(-a.cfg.CDR.CallRetention.Duration)
			dropped, err := maintainer.DropExpiredPartitions(runCtx, cutoff)
			if err != nil {
				return fmt.Errorf("drop sql cdr partitions: %w", err)
			}
			if err := a.store.PurgeCDRReportStateBefore(runCtx, cutoff); err != nil {
				return fmt.Errorf("purge sql cdr report state: %w", err)
			}
			if dropped > 0 {
				a.logger.Info("sql cdr partitions dropped", "partitions", dropped)
			}
			return nil
		})
		if err != nil {
			a.logger.Warn("sql cdr partition retention failed", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

// clickHouseRetentionLoop drops monthly ClickHouse partitions only after the
// configured whole-year retention window and grace period have elapsed.
func (a *App) clickHouseRetentionLoop(ctx context.Context) {
	if a.store == nil || a.store.CDRBackendKind() != "clickhouse" {
		return
	}
	maintainer, ok := a.store.CDR().(clickHousePartitionMaintainer)
	if !ok {
		return
	}
	interval := 24 * time.Hour
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		err := a.store.WithMaintenanceLease(runCtx, "cdr-retention", func() error {
			now := timebase.Now()
			dropped, err := maintainer.DropExpiredPartitions(
				runCtx,
				now,
				a.cfg.ClickHouse.RetentionYears,
				a.cfg.ClickHouse.RetentionGrace.Duration,
			)
			if err != nil {
				return fmt.Errorf("drop clickhouse partitions: %w", err)
			}
			for _, item := range dropped {
				a.logger.Info("clickhouse partition dropped",
					"table", item.Table, "partition", item.Partition)
			}
			cutoff := now.AddDate(-a.cfg.ClickHouse.RetentionYears, 0, 0).Add(-a.cfg.ClickHouse.RetentionGrace.Duration)
			if err := a.store.PurgeCDRReportStateBefore(runCtx, cutoff); err != nil {
				return fmt.Errorf("purge report state: %w", err)
			}
			return nil
		})
		if err != nil {
			a.logger.Warn("clickhouse partition retention failed", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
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

func (a *App) close() {
	if a == nil {
		return
	}
	a.closeOnce.Do(func() {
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
		// waits for its runtime calls and force-hangup goroutines.
		waitTimeout(&a.callsWG, 10*time.Second)
		if a.calls != nil {
			a.calls.Close()
		}
		if a.nodes != nil {
			a.nodes.Close()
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
		if a.checkpointWriter != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := a.checkpointWriter.Close(closeCtx); err != nil {
				a.logger.Warn("cdr checkpoint writer close failed", "error", err)
			}
			cancel()
		}
		if a.registrationStore != nil {
			if err := a.registrationStore.Close(); err != nil {
				a.logger.Warn("registration state store close failed", "error", err)
			}
		}
		if a.directoryStoreCloser != nil {
			if err := a.directoryStoreCloser.Close(); err != nil {
				a.logger.Warn("directory state store close failed", "error", err)
			}
		}
		if a.ownershipStoreCloser != nil {
			if err := a.ownershipStoreCloser.Close(); err != nil {
				a.logger.Warn("ownership state store close failed", "error", err)
			}
		}
		if a.cdrCloser != nil {
			if err := a.cdrCloser.Close(); err != nil {
				a.logger.Warn("cdr backend close failed", "error", err)
			}
		}
		if a.store != nil {
			_ = a.store.Close()
		}
	})
}
