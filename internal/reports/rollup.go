package reports

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/timebase"
)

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

// RollupQueryStore exposes pre-aggregated hourly rollups to the report
// service. Raw QueryStore methods remain the source for current-hour data and
// timeline drill-downs.
type RollupQueryStore interface {
	ForEachCallRollup(ctx context.Context, domain string, from, to time.Time, direction string, fn func(CallRollupRow) error) error
	ForEachQueueRollup(ctx context.Context, domain string, from, to time.Time, queueName string, fn func(QueueRollupRow) error) error
	ForEachAgentStateRollup(ctx context.Context, domain string, userID uint64, from, to time.Time, fn func(AgentStateRollupRow) error) error
	ForEachAgentActivityRollup(ctx context.Context, domain string, userID uint64, from, to time.Time, fn func(AgentActivityRollupRow) error) error
}

// AnsweredCallsCounter optionally supplies exact distinct answered-call
// counts across a multi-bucket range. Bucket rollups cannot sum distinct counts
// across hours without overcounting a call that spans a bucket boundary.
type AnsweredCallsCounter interface {
	CountAnsweredCalls(ctx context.Context, domain string, from, to time.Time, userID uint64) (map[uint64]int64, error)
}

// DirtyBucket identifies one hourly bucket that must be recomputed.
type DirtyBucket struct {
	Domain      string
	BucketStart time.Time
}

// RollupBuilder is implemented by the store to find dirty buckets and rebuild
// one bucket from the immutable/current raw facts.
type RollupBuilder interface {
	DirtyRollupBuckets(ctx context.Context, since time.Time) ([]DirtyBucket, error)
	RebuildRollupBucket(ctx context.Context, domain string, bucketStart time.Time) error
}

type RollupWorkerOptions struct {
	Builder  RollupBuilder
	Domains  []string
	Logger   *slog.Logger
	Interval time.Duration
	Lookback time.Duration
}

// RollupWorker rebuilds dirty hourly buckets. It recomputes the current hour
// for every configured domain on each pass so open agent intervals and
// in-progress attempts stay current, and catches late facts by scanning
// updated_at since the previous pass.
type RollupWorker struct {
	builder  RollupBuilder
	domains  []string
	logger   *slog.Logger
	interval time.Duration
	lookback time.Duration

	mu     sync.Mutex
	closed bool
}

func NewRollupWorker(opts RollupWorkerOptions) *RollupWorker {
	interval := opts.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	lookback := opts.Lookback
	if lookback <= 0 {
		lookback = 24 * time.Hour
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	seen := make(map[string]struct{}, len(opts.Domains))
	domains := make([]string, 0, len(opts.Domains))
	for _, domain := range opts.Domains {
		if domain == "" {
			continue
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		domains = append(domains, domain)
	}
	return &RollupWorker{
		builder:  opts.Builder,
		domains:  domains,
		logger:   logger,
		interval: interval,
		lookback: lookback,
	}
}

// Warmup performs one synchronous rollup pass. The application calls it before
// serving report traffic so a fresh process does not return empty reports while
// the background worker is still starting.
func (w *RollupWorker) Warmup(ctx context.Context) {
	if w == nil || w.builder == nil {
		return
	}
	last := timebase.Now().Add(-w.lookback)
	w.runOnce(ctx, &last)
}

func (w *RollupWorker) Run(ctx context.Context) {
	if w == nil || w.builder == nil {
		return
	}
	last := timebase.Now().Add(-w.lookback)
	w.runOnce(ctx, &last)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runOnce(ctx, &last)
		}
	}
}

func (w *RollupWorker) runOnce(ctx context.Context, last *time.Time) {
	now := timebase.Now()
	started := time.Now()
	buckets, err := w.builder.DirtyRollupBuckets(ctx, *last)
	if err != nil {
		w.logger.Warn("list dirty rollup buckets failed", "error", err)
		metrics.Counter("report_rollup_errors_total", nil).Add(1)
		return
	}
	current := timebase.StartOfHour(now)
	seen := make(map[DirtyBucket]struct{}, len(buckets)+len(w.domains))
	for _, bucket := range buckets {
		if bucket.Domain == "" || bucket.BucketStart.IsZero() {
			continue
		}
		seen[bucket] = struct{}{}
	}
	for _, domain := range w.domains {
		seen[DirtyBucket{Domain: domain, BucketStart: current}] = struct{}{}
	}
	ordered := make([]DirtyBucket, 0, len(seen))
	for bucket := range seen {
		ordered = append(ordered, bucket)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Domain == ordered[j].Domain {
			return ordered[i].BucketStart.Before(ordered[j].BucketStart)
		}
		return ordered[i].Domain < ordered[j].Domain
	})
	allOK := true
	for _, bucket := range ordered {
		if ctx.Err() != nil {
			return
		}
		if err := w.builder.RebuildRollupBucket(ctx, bucket.Domain, bucket.BucketStart); err != nil {
			w.logger.Warn("rebuild report rollup bucket failed",
				"domain", bucket.Domain, "bucket_start", timebase.Format(bucket.BucketStart), "error", err)
			metrics.Counter("report_rollup_errors_total", nil).Add(1)
			allOK = false
			continue
		}
	}
	if allOK {
		*last = now
	}
	metrics.Gauge("report_rollup_lag_seconds", nil).Store(int64(time.Since(started).Seconds()))
	metrics.Gauge("report_rollup_last_success_timestamp", nil).Store(now.Unix())
}
