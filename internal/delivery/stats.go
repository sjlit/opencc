package delivery

import (
	"sync/atomic"

	"github.com/sjlit/opencc/internal/metrics"
)

// MetricNames binds one fact writer's counters and pending gauge. Empty names
// skip that metric so newer writers can share the counter implementation
// before they export every series.
type MetricNames struct {
	Enqueued string
	Written  string
	Dropped  string
	Failed   string
	Pending  string
}

// Stats keeps in-memory counters and mirrors them to Prometheus metrics.
type Stats struct {
	Enqueued atomic.Uint64
	Written  atomic.Uint64
	Dropped  atomic.Uint64
	Failed   atomic.Uint64
	Pending  atomic.Int64

	enqueuedCounter *atomic.Uint64
	writtenCounter  *atomic.Uint64
	droppedCounter  *atomic.Uint64
	failedCounter   *atomic.Uint64
}

// StatsSnapshot is a point-in-time copy used by exported Stats methods and
// tests.
type StatsSnapshot struct {
	Enqueued uint64
	Written  uint64
	Dropped  uint64
	Failed   uint64
	Pending  int64
}

func NewStats(names MetricNames) *Stats {
	s := &Stats{
		enqueuedCounter: metricCounter(names.Enqueued),
		writtenCounter:  metricCounter(names.Written),
		droppedCounter:  metricCounter(names.Dropped),
		failedCounter:   metricCounter(names.Failed),
	}
	if names.Pending != "" {
		metrics.GaugeFunc(names.Pending, nil, func() int64 { return s.Pending.Load() })
	}
	return s
}

func metricCounter(name string) *atomic.Uint64 {
	if name == "" {
		return nil
	}
	return metrics.Counter(name, nil)
}

func (s *Stats) AddEnqueued(n uint64) {
	if s == nil {
		return
	}
	s.Enqueued.Add(n)
	if s.enqueuedCounter != nil {
		s.enqueuedCounter.Add(n)
	}
}

func (s *Stats) AddWritten(n uint64) {
	if s == nil {
		return
	}
	s.Written.Add(n)
	if s.writtenCounter != nil {
		s.writtenCounter.Add(n)
	}
}

func (s *Stats) AddDropped(n uint64) {
	if s == nil {
		return
	}
	s.Dropped.Add(n)
	if s.droppedCounter != nil {
		s.droppedCounter.Add(n)
	}
}

func (s *Stats) AddFailed(n uint64) {
	if s == nil {
		return
	}
	s.Failed.Add(n)
	if s.failedCounter != nil {
		s.failedCounter.Add(n)
	}
}

func (s *Stats) SetPending(n int64) {
	if s == nil {
		return
	}
	s.Pending.Store(n)
}

func (s *Stats) Snapshot() StatsSnapshot {
	if s == nil {
		return StatsSnapshot{}
	}
	return StatsSnapshot{
		Enqueued: s.Enqueued.Load(),
		Written:  s.Written.Load(),
		Dropped:  s.Dropped.Load(),
		Failed:   s.Failed.Load(),
		Pending:  s.Pending.Load(),
	}
}
