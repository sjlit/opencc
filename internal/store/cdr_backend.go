package store

import (
	"context"
	"hash/fnv"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/reports/facts"
)

// CDRCallRollupAggregate is one backend-neutral hourly call aggregate row.
type CDRCallRollupAggregate struct {
	Direction                string
	Total                    int64
	SystemAnswered           int64
	Answered                 int64
	BillSeconds              int64
	AgentTalkSeconds         int64
	AnsweredBillSeconds      int64
	AnsweredAgentTalkSeconds int64
}

// CDRQueueRollupAggregate is one backend-neutral hourly queue aggregate row.
type CDRQueueRollupAggregate struct {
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

// CDRAgentActivityAggregate is one agent activity row for an hourly bucket.
type CDRAgentActivityAggregate struct {
	UserID      uint64
	Offered     int64
	Answered    int64
	TalkSeconds int64
}

// CDRFactWriter is the immutable final-fact write surface.
type CDRFactWriter interface {
	AppendFinalCall(ctx context.Context, record cdr.Record) error
	AppendFinalCalls(ctx context.Context, records []cdr.Record) error
	AppendFinalQueueAttempt(ctx context.Context, record cdr.QueueAttemptRecord) error
	AppendFinalQueueAttempts(ctx context.Context, records []cdr.QueueAttemptRecord) error
	InsertFlow(ctx context.Context, record cdr.FlowRecord) error
	InsertFlows(ctx context.Context, records []cdr.FlowRecord) error
}

// CDRQueryStore is the CDR read API surface.
type CDRQueryStore interface {
	ListCalls(ctx context.Context, filter CDRCallFilter) ([]CDRCall, int64, error)
	GetCall(ctx context.Context, domain, node, callID string) (*CDRCallDetail, error)
	ListQueueAttempts(ctx context.Context, filter CDRQueueAttemptFilter) ([]CDRQueueAttempt, int64, error)
}

// CDRFlowStepStore reads and trims flow execution facts.
type CDRFlowStepStore interface {
	ListFlowSteps(ctx context.Context, runID string) ([]flow.FlowRunStep, error)
	PurgeFlowStepsBefore(ctx context.Context, before time.Time) (int64, error)
}

// CDRReportSource streams raw facts and aggregate rows for report building.
type CDRReportSource interface {
	ForEachCallRow(ctx context.Context, domain string, from, to time.Time, fn func(facts.CallRow) error) error
	ForEachQueueAttemptRow(ctx context.Context, domain string, from, to time.Time, queueName string, fn func(facts.QueueAttemptRow) error) error
	ForEachAgentLegRow(ctx context.Context, domain string, from, to time.Time, userID uint64, fn func(facts.AgentLegRow) error) error
	BootstrapEarliest(ctx context.Context, kind, domain string, now time.Time) (time.Time, bool, error)
	AggregateCallRollup(ctx context.Context, domain string, from, to time.Time) ([]CDRCallRollupAggregate, error)
	AggregateQueueRollup(ctx context.Context, domain string, from, to time.Time) ([]CDRQueueRollupAggregate, error)
	AggregateAgentActivity(ctx context.Context, domain string, from, to time.Time) ([]CDRAgentActivityAggregate, map[uint64]int64, error)
}

// CDRAnnotationStore stores projected wrap-up dispositions in the fact backend.
type CDRAnnotationStore interface {
	UpsertCallAnnotation(ctx context.Context, disposition CallDisposition) error
}

// CDRRetentionStore enforces fact retention.
type CDRRetentionStore interface {
	PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error)
}

// CDRBackend is the composition of all CDR backend roles. Consumers should
// accept the narrower role interface they actually need.
type CDRBackend interface {
	CDRFactWriter
	CDRQueryStore
	CDRFlowStepStore
	CDRReportSource
	CDRAnnotationStore
	CDRRetentionStore
}

// rollupBucketStore is an optional capability for backends that store
// pre-aggregated hourly report buckets outside the primary database.
type rollupBucketStore interface {
	upsertReportRollupBucket(ctx context.Context, kind, domain string, bucketStart time.Time, version uint64, payload any) error
	forEachReportRollupBucket(ctx context.Context, kind, domain string, from, to time.Time, fn func(bucketStart time.Time, payload string) error) error
}

const defaultMaxCallLookback = 24 * time.Hour

const cdrLockShardCount = 64

// cdrCallLocks serializes CDR call and queue-attempt writes for the same
// node/call pair inside one process.
type cdrCallLocks struct {
	shards [cdrLockShardCount]sync.Mutex
}

func newCDRCallLocks() *cdrCallLocks { return &cdrCallLocks{} }

func (l *cdrCallLocks) lock(keys []string) func() {
	if l == nil || len(keys) == 0 {
		return func() {}
	}
	shardSet := make(map[int]struct{}, len(keys))
	for _, key := range keys {
		h := fnv.New32a()
		_, _ = h.Write([]byte(key))
		shardSet[int(h.Sum32()%cdrLockShardCount)] = struct{}{}
	}
	shards := make([]int, 0, len(shardSet))
	for shard := range shardSet {
		shards = append(shards, shard)
	}
	sort.Ints(shards)
	for _, shard := range shards {
		l.shards[shard].Lock()
	}
	return func() {
		for i := len(shards) - 1; i >= 0; i-- {
			l.shards[shards[i]].Unlock()
		}
	}
}
