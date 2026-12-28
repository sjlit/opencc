package configsync

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
	"github.com/sjlit/opencc/internal/store"
)

const (
	configRetryInitialDelay = time.Second
	configRetryMaxDelay     = 30 * time.Second
)

// ConfigController is the single owner of the desired configuration snapshot
// and its derived runtime consumers. Config writes commit to the database and
// call Notify; Run loads one snapshot and applies queues and gateways in order.
type configSnapshotLoader interface {
	LoadConfigSnapshot(ctx context.Context) (*store.ConfigSnapshot, error)
}

type queueReloader interface {
	ReloadAll(ctx context.Context, defs []queue.QueueDefinition, generation uint64) error
}

type gatewayDesiredApplier interface {
	SetDesired(gen uint64, gateways []routing.Trunk)
	Status() configstate.GatewayStatus
}

type ConfigController struct {
	store    configSnapshotLoader
	logger   *slog.Logger
	queues   queueReloader
	gateways gatewayDesiredApplier

	current atomic.Pointer[store.ConfigSnapshot]
	wake    chan struct{}
	dirty   atomic.Bool

	mu                  sync.Mutex
	notifySeq           uint64
	attemptedSeq        uint64
	pending             bool
	changeCh            chan struct{}
	desiredGen          uint64
	routingGen          uint64
	queuesAppliedGen    uint64
	loadedAt            time.Time
	lastAttemptAt       time.Time
	lastSuccessAt       time.Time
	lastError           string
	consecutiveFailures int
}

func NewConfigController(
	st configSnapshotLoader,
	logger *slog.Logger,
	queues queueReloader,
	gateways gatewayDesiredApplier,
) *ConfigController {
	if logger == nil {
		logger = slog.Default()
	}
	return &ConfigController{
		store:    st,
		logger:   logger,
		queues:   queues,
		gateways: gateways,
		wake:     make(chan struct{}, 1),
		changeCh: make(chan struct{}),
	}
}

// Initialize loads the initial snapshot synchronously and applies queues before
// HTTP traffic starts. Gateways are handed to the background reconciler.
func (c *ConfigController) Initialize(ctx context.Context) error {
	snapshot, err := c.store.LoadConfigSnapshot(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	snapshot.Generation = 1
	snapshot.LoadedAt = now
	if c.queues != nil {
		if err := c.queues.ReloadAll(ctx, snapshot.QueueDefinitions(), snapshot.Generation); err != nil {
			return err
		}
	}
	c.current.Store(snapshot)
	c.mu.Lock()
	c.desiredGen = snapshot.Generation
	c.routingGen = snapshot.Generation
	c.queuesAppliedGen = snapshot.Generation
	c.loadedAt = now
	c.lastAttemptAt = now
	c.lastSuccessAt = now
	c.lastError = ""
	c.consecutiveFailures = 0
	c.pending = false
	c.broadcastLocked()
	c.mu.Unlock()
	if c.gateways != nil {
		c.gateways.SetDesired(snapshot.Generation, snapshot.ListGateways())
	}
	return nil
}

// Notify wakes the reconcile loop after a committed configuration write. It
// never blocks the HTTP handler.
func (c *ConfigController) Notify() {
	if c == nil {
		return
	}
	c.notify()
}

// NotifyAndWaitRouting is used by write handlers to ensure the next reconcile
// attempt has loaded a snapshot that started after the committed write. The
// attempt may still fail; its error is surfaced through Status.
func (c *ConfigController) NotifyAndWaitRouting(ctx context.Context) {
	if c == nil {
		return
	}
	target := c.notify()
	for {
		c.mu.Lock()
		done := c.attemptedSeq >= target
		ch := c.changeCh
		c.mu.Unlock()
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ch:
		}
	}
}

func (c *ConfigController) notify() uint64 {
	c.mu.Lock()
	c.notifySeq++
	target := c.notifySeq
	c.pending = true
	c.dirty.Store(true)
	c.broadcastLocked()
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return target
}

func (c *ConfigController) broadcastLocked() {
	if c.changeCh != nil {
		close(c.changeCh)
	}
	c.changeCh = make(chan struct{})
}

// Run reconciles configuration until ctx is cancelled.
func (c *ConfigController) Run(ctx context.Context) {
	if c == nil {
		return
	}
	delay := configRetryInitialDelay
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		}
		for {
			if ctx.Err() != nil {
				return
			}
			err := c.reconcileOnce(ctx)
			if err == nil {
				delay = configRetryInitialDelay
				if c.dirty.Load() {
					continue
				}
				// Drain a stale wake left by a Notify that was already folded
				// into this reconcile; re-check dirty in case a new Notify
				// raced the drain.
				select {
				case <-c.wake:
				default:
				}
				if c.dirty.Load() {
					continue
				}
				break
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-c.wake:
				timer.Stop()
			}
			if delay < configRetryMaxDelay {
				delay *= 2
				if delay > configRetryMaxDelay {
					delay = configRetryMaxDelay
				}
			}
		}
	}
}

func (c *ConfigController) reconcileOnce(ctx context.Context) error {
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("config_reconcile_duration_seconds", nil, time.Since(started))
	}()
	now := time.Now()
	c.mu.Lock()
	seqBefore := c.notifySeq
	c.dirty.Store(false)
	c.mu.Unlock()

	snapshot, err := c.store.LoadConfigSnapshot(ctx)
	if err != nil {
		c.mu.Lock()
		if seqBefore > c.attemptedSeq {
			c.attemptedSeq = seqBefore
		}
		c.broadcastLocked()
		c.mu.Unlock()
		c.recordFailure(now, err)
		return err
	}
	c.mu.Lock()
	nextGen := c.desiredGen + 1
	c.mu.Unlock()
	snapshot.Generation = nextGen
	snapshot.LoadedAt = now

	// Publish the routing view as soon as the database read succeeds; /fs/xml
	// then serves the new desired state while queues/gateways converge.
	c.current.Store(snapshot)
	c.mu.Lock()
	c.desiredGen = nextGen
	c.routingGen = nextGen
	c.loadedAt = now
	c.lastAttemptAt = now
	if seqBefore > c.attemptedSeq {
		c.attemptedSeq = seqBefore
	}
	c.broadcastLocked()
	c.mu.Unlock()

	if c.queues != nil {
		if err := c.queues.ReloadAll(ctx, snapshot.QueueDefinitions(), nextGen); err != nil {
			c.recordFailure(now, err)
			return err
		}
	}
	c.mu.Lock()
	c.queuesAppliedGen = nextGen
	c.lastSuccessAt = now
	c.lastError = ""
	c.consecutiveFailures = 0
	if !c.dirty.Load() {
		c.pending = false
	}
	c.broadcastLocked()
	c.mu.Unlock()
	metrics.Counter("config_reconcile_total", map[string]string{"result": "success"}).Add(1)
	if c.gateways != nil {
		c.gateways.SetDesired(nextGen, snapshot.ListGateways())
	}
	return nil
}

func (c *ConfigController) recordFailure(at time.Time, err error) {
	c.mu.Lock()
	c.lastAttemptAt = at
	c.lastError = err.Error()
	c.consecutiveFailures++
	c.mu.Unlock()
	metrics.Counter("config_reconcile_failures_total", nil).Add(1)
	metrics.Counter("config_reconcile_total", map[string]string{"result": "failure"}).Add(1)
	if c.logger != nil {
		c.logger.Warn("config reconcile failed", "error", err)
	}
}

// Current returns the latest desired snapshot used by /fs/xml and flows.
func (c *ConfigController) Current() *store.ConfigSnapshot {
	if c == nil {
		return nil
	}
	return c.current.Load()
}

// Status reports desired/applied state for the config API.
// DomainExists exposes the loaded domain set to the fsxml provider.
func (c *ConfigController) DomainExists(_ context.Context, raw string) (bool, error) {
	snap := c.Current()
	return snap != nil && snap.DomainExists(raw), nil
}

func (c *ConfigController) Status() configstate.ConfigStatus {
	status := configstate.ConfigStatus{}
	if c == nil {
		return status
	}
	snapshot := c.Current()
	if snapshot != nil {
		status.Generation = snapshot.Generation
		status.RoutingGeneration = snapshot.Generation
		status.LoadedAt = snapshot.LoadedAt
		status.Devices, status.InboundRoutes, status.Trunks, status.OutboundRoutes, status.Queues = snapshot.Counts()
	}
	c.mu.Lock()
	status.Generation = c.desiredGen
	status.RoutingGeneration = c.routingGen
	status.QueuesAppliedGeneration = c.queuesAppliedGen
	status.LoadedAt = c.loadedAt
	status.LastAttemptAt = c.lastAttemptAt
	status.LastSuccessAt = c.lastSuccessAt
	status.LastError = c.lastError
	status.ConsecutiveFailures = c.consecutiveFailures
	status.Pending = c.pending
	c.mu.Unlock()

	if c.gateways != nil {
		gatewayStatus := c.gateways.Status()
		status.GatewaysAppliedGeneration = gatewayStatus.AppliedGeneration
		status.Pending = status.Pending || gatewayStatus.Pending
		if gatewayStatus.LastError != "" {
			if status.LastError == "" {
				status.LastError = gatewayStatus.LastError
			} else {
				status.LastError += "; " + gatewayStatus.LastError
			}
		}
		if gatewayStatus.ConsecutiveFailures > status.ConsecutiveFailures {
			status.ConsecutiveFailures = gatewayStatus.ConsecutiveFailures
		}
		if gatewayStatus.LastAttemptAt.After(status.LastAttemptAt) {
			status.LastAttemptAt = gatewayStatus.LastAttemptAt
		}
	}
	status.Pending = status.Pending ||
		snapshot == nil ||
		status.QueuesAppliedGeneration < status.Generation ||
		status.ConsecutiveFailures > 0 ||
		status.LastError != ""
	return status
}

// The controller implements the fsxml provider interfaces and the IVR active
// flow resolver by delegating to the current immutable snapshot.

func (c *ConfigController) GetDevice(_ context.Context, domain, number string) (*store.Device, error) {
	return c.Current().GetDevice(domain, number)
}

func (c *ConfigController) ListDevices(_ context.Context, domain string) ([]store.Device, error) {
	return c.Current().ListDevices(domain), nil
}

func (c *ConfigController) GetRemoteRegister(_ context.Context, domain, user string) (*routing.Trunk, error) {
	return c.Current().GetRemoteRegister(domain, user)
}

func (c *ConfigController) ListRemoteRegisters(_ context.Context, domain string) ([]routing.Trunk, error) {
	return c.Current().ListRemoteRegisters(domain), nil
}

func (c *ConfigController) ListGateways(context.Context) ([]routing.Trunk, error) {
	return c.Current().ListGateways(), nil
}

func (c *ConfigController) LookupInbound(_ context.Context, domain, destination string) (string, int, bool, error) {
	return c.Current().LookupInbound(domain, destination)
}

func (c *ConfigController) LookupOutbound(_ context.Context, domain, destination string) (*store.OutboundRoute, *routing.Trunk, error) {
	return c.Current().LookupOutbound(domain, destination)
}

func (c *ConfigController) ResolveFlowActive(_ context.Context, domain, flowID string) (int, bool) {
	snapshot := c.Current()
	if snapshot == nil {
		return 0, false
	}
	return snapshot.ActiveFlowVersion(domain, flowID)
}

// CalendarOpen evaluates a named calendar in the current configuration
// snapshot for the IVR schedule node.
func (c *ConfigController) CalendarOpen(domain, name string, at time.Time) (bool, bool, error) {
	snapshot := c.Current()
	if snapshot == nil {
		return false, false, nil
	}
	return snapshot.CalendarOpen(domain, name, at)
}

// InCallerList checks membership in a named caller list from the current
// configuration snapshot for the in_list expression function.
func (c *ConfigController) InCallerList(domain, name, number string) (bool, bool, error) {
	snapshot := c.Current()
	if snapshot == nil {
		return false, false, nil
	}
	return snapshot.InCallerList(domain, name, number)
}
