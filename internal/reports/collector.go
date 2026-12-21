package reports

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

const (
	defaultCollectorInterval = time.Second
	defaultTouchInterval     = 30 * time.Second
	collectorWriteTimeout    = 2 * time.Second
)

// ViewSource provides the current runtime agent views for a domain.
type ViewSource interface {
	Agents(domain string) []telephony.AgentView
}

// CollectorOptions configures the agent state history collector.
type CollectorOptions struct {
	Domains       []string
	Views         ViewSource
	Store         HistoryStore
	Logger        *slog.Logger
	Interval      time.Duration
	TouchInterval time.Duration
	Now           func() time.Time
}

type collectorKey struct {
	domain string
	userID uint64
}

type openInterval struct {
	id          uint64
	state       string
	pauseReason string
	callID      string
	lastTouch   time.Time
	// closing is set when a transition tried to close the DB row but the
	// write failed. The row is kept so it can be retried and no second open
	// interval for the same key is created in the meantime.
	closing bool
}

// Collector samples runtime agent state and persists continuous intervals.
// It runs on its own goroutine; a failed write is logged and does not block
// call processing.
type Collector struct {
	domains       []string
	views         ViewSource
	store         HistoryStore
	logger        *slog.Logger
	interval      time.Duration
	touchInterval time.Duration
	now           func() time.Time

	mu      sync.Mutex
	open    map[collectorKey]*openInterval
	started bool
}

func NewCollector(opts CollectorOptions) *Collector {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultCollectorInterval
	}
	touch := opts.TouchInterval
	if touch <= 0 {
		touch = defaultTouchInterval
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	domains := make([]string, 0, len(opts.Domains))
	seen := make(map[string]struct{}, len(opts.Domains))
	for _, d := range opts.Domains {
		d = telephony.NormalizeDomain(d)
		if d == "" {
			continue
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		domains = append(domains, d)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Collector{
		domains:       domains,
		views:         opts.Views,
		store:         opts.Store,
		logger:        logger,
		interval:      interval,
		touchInterval: touch,
		now:           now,
		open:          make(map[collectorKey]*openInterval),
	}
}

// Run closes stale open rows from a previous process and then samples until
// ctx is cancelled. Open rows are closed as "shutdown" before returning.
func (c *Collector) Run(ctx context.Context) {
	if c == nil || c.store == nil || c.views == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, collectorWriteTimeout)
	if closed, err := c.store.CloseStaleOpen(writeCtx, "interrupted"); err != nil {
		if ctx.Err() == nil {
			c.logger.Warn("close stale agent intervals failed", "error", err)
			metrics.Counter("agent_history_write_failures_total", map[string]string{"op": "close_stale"}).Add(1)
		}
	} else if closed > 0 {
		c.logger.Info("closed stale agent intervals", "intervals", closed)
	}
	cancel()

	c.tick(ctx)
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	defer c.closeOpen()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.tick(ctx)
		}
	}
}

func (c *Collector) closeOpen() {
	c.mu.Lock()
	items := make([]*openInterval, 0, len(c.open))
	for _, item := range c.open {
		items = append(items, item)
	}
	c.open = make(map[collectorKey]*openInterval)
	c.mu.Unlock()
	if len(items) == 0 {
		return
	}
	nowEpoch := c.now().Unix()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, item := range items {
		if err := c.store.CloseInterval(ctx, item.id, nowEpoch, "shutdown"); err != nil {
			c.logger.Warn("close agent interval on shutdown failed", "interval_id", item.id, "error", err)
			metrics.Counter("agent_history_write_failures_total", map[string]string{"op": "close_shutdown"}).Add(1)
		}
	}
}

func (c *Collector) tick(ctx context.Context) {
	if c == nil || c.views == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	now := c.now()
	nowEpoch := now.Unix()
	current := make(map[collectorKey]Classification)
	for _, domain := range c.domains {
		if ctx.Err() != nil {
			return
		}
		for _, view := range c.views.Agents(domain) {
			if view.UserID == 0 {
				continue
			}
			cls := Classify(view, now)
			if cls.State == StateLoggedOut {
				continue
			}
			current[collectorKey{domain: domain, userID: view.UserID}] = cls
		}
	}

	c.mu.Lock()
	openSnapshot := make(map[collectorKey]openInterval, len(c.open))
	for key, item := range c.open {
		openSnapshot[key] = *item
	}
	c.mu.Unlock()

	writeCtx, cancel := context.WithTimeout(ctx, collectorWriteTimeout)
	defer cancel()

	// Close intervals that ended or changed.
	keys := make([]collectorKey, 0, len(openSnapshot))
	for key := range openSnapshot {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].domain == keys[j].domain {
			return keys[i].userID < keys[j].userID
		}
		return keys[i].domain < keys[j].domain
	})
	for _, key := range keys {
		item := openSnapshot[key]
		cls, present := current[key]
		same := present && item.state == cls.State && item.pauseReason == cls.PauseReason && item.callID == cls.CallID
		if same {
			if item.closing {
				c.mu.Lock()
				if open := c.open[key]; open != nil {
					open.closing = false
				}
				c.mu.Unlock()
			}
			continue
		}
		if err := c.store.CloseInterval(writeCtx, item.id, nowEpoch, "transition"); err != nil {
			c.logger.Warn("close agent interval failed", "interval_id", item.id, "error", err)
			metrics.Counter("agent_history_write_failures_total", map[string]string{"op": "close"}).Add(1)
			// Keep the old row in memory and retry next tick. Creating a new
			// open row now would double-count both until a restart.
			c.mu.Lock()
			if open := c.open[key]; open != nil {
				open.closing = true
			}
			c.mu.Unlock()
			continue
		}
		c.mu.Lock()
		delete(c.open, key)
		c.mu.Unlock()
	}

	// Open intervals for new or changed states.
	curKeys := make([]collectorKey, 0, len(current))
	for key := range current {
		curKeys = append(curKeys, key)
	}
	sort.Slice(curKeys, func(i, j int) bool {
		if curKeys[i].domain == curKeys[j].domain {
			return curKeys[i].userID < curKeys[j].userID
		}
		return curKeys[i].domain < curKeys[j].domain
	})
	for _, key := range curKeys {
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		_, stillOpen := c.open[key]
		c.mu.Unlock()
		if stillOpen {
			// A previous interval for this key failed to close (closing) or
			// is still open; wait until it is closed successfully.
			continue
		}
		cls := current[key]
		id, err := c.store.CreateInterval(writeCtx, StateInterval{
			Domain:        key.domain,
			UserID:        key.userID,
			DeviceNumber:  cls.DeviceNumber,
			State:         cls.State,
			PauseReason:   cls.PauseReason,
			CallID:        cls.CallID,
			StartedEpoch:  nowEpoch,
			LastSeenEpoch: nowEpoch,
		})
		if err != nil {
			c.logger.Warn("create agent interval failed", "domain", key.domain, "user_id", key.userID, "state", cls.State, "error", err)
			metrics.Counter("agent_history_write_failures_total", map[string]string{"op": "create"}).Add(1)
			continue
		}
		metrics.Counter("agent_history_intervals_created_total", nil).Add(1)
		c.mu.Lock()
		c.open[key] = &openInterval{
			id:          id,
			state:       cls.State,
			pauseReason: cls.PauseReason,
			callID:      cls.CallID,
			lastTouch:   now,
		}
		c.mu.Unlock()
	}

	// Refresh last_seen for intervals that remain open.
	var touchIDs []uint64
	c.mu.Lock()
	for _, item := range c.open {
		if item.closing {
			continue
		}
		if now.Sub(item.lastTouch) >= c.touchInterval {
			touchIDs = append(touchIDs, item.id)
			item.lastTouch = now
		}
	}
	c.mu.Unlock()
	if len(touchIDs) > 0 {
		if err := c.store.TouchIntervals(writeCtx, touchIDs, nowEpoch); err != nil {
			c.logger.Warn("touch agent intervals failed", "error", err)
			metrics.Counter("agent_history_write_failures_total", map[string]string{"op": "touch"}).Add(1)
		}
	}
	metrics.Gauge("agent_history_open_intervals", nil).Store(int64(len(c.open)))
}
