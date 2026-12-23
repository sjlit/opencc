package reports

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/timebase"
)

const (
	RollupKindCalls         = "calls"
	RollupKindQueues        = "queues"
	RollupKindAgentState    = "agent_state"
	RollupKindAgentActivity = "agent_activity"
)

// RollupKinds is the complete set of report rollup families.
var RollupKinds = []string{
	RollupKindCalls,
	RollupKindQueues,
	RollupKindAgentState,
	RollupKindAgentActivity,
}

// ErrReportRecomputing marks a report request whose historical window contains
// an hourly bucket currently being rebuilt after late facts changed it.
var ErrReportRecomputing = errors.New("report data is being recomputed")

// ErrReportStoreUnavailable is returned when the configured store cannot
// serve pre-aggregated rollups. Report endpoints never fall back to raw scans.
var ErrReportStoreUnavailable = errors.New("report store does not support rollups")

// RecomputingError reports which closed buckets are still pending. The report
// service never reads a stale rollup row in this case.
type RecomputingError struct {
	Kind       string
	Domain     string
	Buckets    []time.Time
	RetryAfter time.Duration
}

func (e *RecomputingError) Error() string {
	if e == nil {
		return ErrReportRecomputing.Error()
	}
	if len(e.Buckets) > 0 {
		return fmt.Sprintf("report data is being recomputed for %d hour bucket(s) starting %s",
			len(e.Buckets), timebase.Format(e.Buckets[0]))
	}
	return ErrReportRecomputing.Error()
}

func (e *RecomputingError) Unwrap() error { return ErrReportRecomputing }

// BucketTask is one claimed closed-hour rebuild job.
type BucketTask struct {
	Kind        string
	Domain      string
	BucketStart time.Time
	Revision    uint64
	ClaimedBy   string
}

// RollupBuilder is implemented by the store. All mutation of report_buckets,
// report_watermarks and rollup rows happens inside the store under row locks.
type RollupBuilder interface {
	EnsureReportBuckets(ctx context.Context, domains []string, now time.Time) error
	ClaimRollupBuckets(ctx context.Context, workerID string, now time.Time, limit int) ([]BucketTask, error)
	RebuildRollupBucket(ctx context.Context, task BucketTask, closedBoundary time.Time) error
	FailRollupBucket(ctx context.Context, task BucketTask, failure string, now time.Time) error
}

// ReportWindow describes the closed hourly range currently readable for one
// report kind and domain. Both bounds are exclusive/inclusive as follows:
// StartAt is the earliest published boundary and DataUntil is the exclusive end.
type ReportWindow struct {
	StartAt     time.Time
	DataUntil   time.Time
	Initialized bool
	Backfilling bool
}

// ReportWindowStore exposes report publication state to the report service.
type ReportWindowStore interface {
	ReportWindow(ctx context.Context, kind, domain string, now time.Time) (ReportWindow, error)
	PendingBuckets(ctx context.Context, kind, domain string, from, to time.Time) ([]time.Time, error)
}

// RollupBucketState is the version snapshot used to verify a report read did
// not race with a dirty write or a worker rebuild.
type RollupBucketState struct {
	BucketStart   time.Time
	Status        string
	Revision      uint64
	BuiltRevision uint64
}

// RollupStateStore exposes bucket versions for read-stability verification.
type RollupStateStore interface {
	RollupBucketStates(ctx context.Context, kind, domain string, from, to time.Time) ([]RollupBucketState, error)
}

// RollupQueryStore exposes pre-aggregated hourly rollup rows.
type RollupQueryStore interface {
	ForEachCallRollup(ctx context.Context, domain string, from, to time.Time, direction string, fn func(CallRollupRow) error) error
	ForEachQueueRollup(ctx context.Context, domain string, from, to time.Time, queueName string, fn func(QueueRollupRow) error) error
	ForEachAgentStateRollup(ctx context.Context, domain string, userID uint64, from, to time.Time, fn func(AgentStateRollupRow) error) error
	ForEachAgentActivityRollup(ctx context.Context, domain string, userID uint64, from, to time.Time, fn func(AgentActivityRollupRow) error) error
}

// Rollup rows are the pre-aggregated hourly facts produced by the rollup
// worker and consumed by report queries.
type CallRollupRow struct {
	BucketStart              time.Time
	Direction                string
	Total                    int64
	SystemAnswered           int64
	Answered                 int64
	AnsweredBillSeconds      int64
	AnsweredAgentTalkSeconds int64
	BillSeconds              int64
	AgentTalkSeconds         int64
}

type QueueRollupRow struct {
	BucketStart            time.Time
	QueueName              string
	Result                 string
	Count                  int64
	Finished               int64
	WaitSumSeconds         int64
	WaitCount              int64
	AnsweredWaitSumSeconds int64
	AnsweredCount          int64
	AnsweredWithinTarget   int64
	MaxWaitSeconds         int64
}

type AgentStateRollupRow struct {
	BucketStart    time.Time
	UserID         uint64
	State          string
	PauseReason    string
	DurationMillis int64
}

type AgentActivityRollupRow struct {
	BucketStart   time.Time
	UserID        uint64
	Offered       int64
	Answered      int64
	AnsweredCalls int64
	TalkSeconds   int64
}

type RollupWorkerOptions struct {
	Builder  RollupBuilder
	Domains  []string
	Logger   *slog.Logger
	Interval time.Duration
	WorkerID string
}

const (
	defaultRollupInterval  = 30 * time.Second
	rollupClaimBatch       = 32
	maxBucketsPerWorkerRun = 1024
)

// RollupWorker maintains report buckets from dirty markers written in the
// same transaction as the underlying facts. It never scans raw fact tables to
// discover changes, and it never builds the open current hour.
type RollupWorker struct {
	builder  RollupBuilder
	domains  []string
	logger   *slog.Logger
	interval time.Duration
	workerID string

	mu     sync.Mutex
	closed bool
}

func NewRollupWorker(opts RollupWorkerOptions) *RollupWorker {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultRollupInterval
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	seen := make(map[string]struct{}, len(opts.Domains))
	domains := make([]string, 0, len(opts.Domains))
	for _, domain := range opts.Domains {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if domain == "" {
			continue
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	workerID := strings.TrimSpace(opts.WorkerID)
	if workerID == "" {
		workerID = "report-worker-" + uuid.NewString()[:8]
	}
	return &RollupWorker{
		builder:  opts.Builder,
		domains:  domains,
		logger:   logger,
		interval: interval,
		workerID: workerID,
	}
}

// Run performs one pass immediately, then repeats on the configured interval.
func (w *RollupWorker) Run(ctx context.Context) {
	if w == nil || w.builder == nil {
		return
	}
	w.runOnce(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

// Warmup performs one bounded pass without waiting for the periodic ticker.
func (w *RollupWorker) Warmup(ctx context.Context) {
	if w == nil || w.builder == nil {
		return
	}
	w.runOnce(ctx)
}

func (w *RollupWorker) runOnce(ctx context.Context) {
	if w == nil || w.builder == nil || ctx.Err() != nil {
		return
	}
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("report_rollup_duration_seconds", nil, time.Since(started))
	}()
	now := timebase.Now()
	closedBoundary := timebase.StartOfHour(now)

	if err := w.builder.EnsureReportBuckets(ctx, w.domains, now); err != nil {
		w.logger.Warn("ensure report buckets failed", "error", err)
		metrics.Counter("report_rollup_errors_total", map[string]string{"stage": "ensure"}).Add(1)
		return
	}

	processed := 0
	backlog := false
	for processed < maxBucketsPerWorkerRun {
		if ctx.Err() != nil {
			return
		}
		tasks, err := w.builder.ClaimRollupBuckets(ctx, w.workerID, timebase.Now(), rollupClaimBatch)
		if err != nil {
			w.logger.Warn("claim report buckets failed", "error", err)
			metrics.Counter("report_rollup_errors_total", map[string]string{"stage": "claim"}).Add(1)
			return
		}
		if len(tasks) == 0 {
			break
		}
		for _, task := range tasks {
			if ctx.Err() != nil {
				return
			}
			processed++
			if err := w.builder.RebuildRollupBucket(ctx, task, closedBoundary); err != nil {
				w.logger.Warn("rebuild report rollup bucket failed",
					"kind", task.Kind,
					"domain", task.Domain,
					"bucket_start", timebase.Format(task.BucketStart),
					"error", err)
				metrics.Counter("report_rollup_errors_total", map[string]string{"stage": "rebuild", "kind": task.Kind}).Add(1)
				if failErr := w.builder.FailRollupBucket(ctx, task, err.Error(), timebase.Now()); failErr != nil {
					w.logger.Warn("record report bucket failure failed",
						"kind", task.Kind, "domain", task.Domain,
						"bucket_start", timebase.Format(task.BucketStart), "error", failErr)
				}
				continue
			}
			metrics.Counter("report_rollup_rebuilt_total", map[string]string{"kind": task.Kind}).Add(1)
		}
		if processed >= maxBucketsPerWorkerRun {
			backlog = true
		}
	}
	if backlog {
		metrics.Counter("report_rollup_backlog_total", nil).Add(1)
	}
	metrics.Gauge("report_rollup_lag_seconds", nil).Store(int64(time.Since(started).Seconds()))
	metrics.Gauge("report_rollup_last_success_timestamp", nil).Store(now.Unix())
}
