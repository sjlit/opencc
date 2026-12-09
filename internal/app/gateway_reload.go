package app

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
)

type gatewayReloadRequest struct {
	profile string
	gateway string
}

// GatewayReloader coalesces trunk changes and applies them to FreeSWITCH in the
// background. reloadxml + sofia rescan can take longer than an HTTP write
// timeout, so callers only enqueue work. Pending requests are stored in a map
// (not a bounded channel) so the last change can never be dropped.
type GatewayReloader struct {
	nodes  *esl.NodeManager
	logger *slog.Logger

	mutex   sync.Mutex
	pending map[string]map[string]struct{}
	wake    chan struct{}
	closed  atomic.Bool

	retryMutex sync.Mutex
	retries    map[string]int
}

func NewGatewayReloader(nodes *esl.NodeManager, logger *slog.Logger) *GatewayReloader {
	if logger == nil {
		logger = slog.Default()
	}
	return &GatewayReloader{
		nodes:   nodes,
		logger:  logger,
		pending: make(map[string]map[string]struct{}),
		wake:    make(chan struct{}, 1),
		retries: make(map[string]int),
	}
}

func (r *GatewayReloader) RequestGateway(profile string) {
	r.resetRetries(profile)
	r.enqueue(gatewayReloadRequest{profile: profile})
}

func (r *GatewayReloader) RequestKillGateway(profile, gateway string) {
	r.resetRetries(profile)
	r.enqueue(gatewayReloadRequest{profile: profile, gateway: gateway})
}

// Close prevents timers created by scheduleRetry from enqueueing work after
// shutdown. It is safe to call more than once.
func (r *GatewayReloader) Close() {
	if r == nil {
		return
	}
	r.closed.Store(true)
}

func (r *GatewayReloader) resetRetries(profile string) {
	if r == nil {
		return
	}
	if profile == "" {
		profile = "default"
	}
	r.retryMutex.Lock()
	delete(r.retries, profile)
	r.retryMutex.Unlock()
}

func (r *GatewayReloader) enqueue(req gatewayReloadRequest) {
	if r == nil || r.closed.Load() {
		return
	}
	profile := req.profile
	if profile == "" {
		profile = "default"
	}
	r.mutex.Lock()
	if r.pending[profile] == nil {
		r.pending[profile] = make(map[string]struct{})
	}
	if req.gateway != "" {
		r.pending[profile][req.gateway] = struct{}{}
	}
	r.mutex.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *GatewayReloader) Run(ctx context.Context) {
	if r == nil || r.nodes == nil {
		return
	}
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(2 * time.Second)
		case <-timer.C:
			pending := r.takePending()
			if len(pending) == 0 {
				continue
			}
			r.apply(ctx, pending)
		}
	}
}

func (r *GatewayReloader) takePending() map[string]map[string]struct{} {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if len(r.pending) == 0 {
		return nil
	}
	pending := r.pending
	r.pending = make(map[string]map[string]struct{})
	return pending
}

const (
	gatewayReloadRetryDelay = 10 * time.Second
	gatewayReloadMaxRetries = 5
)

func (r *GatewayReloader) apply(ctx context.Context, pending map[string]map[string]struct{}) {
	for profile, gateways := range pending {
		failed := false
		for _, stats := range r.nodes.Stats() {
			if !stats.Connected {
				continue
			}
			client, ok := r.nodes.Get(stats.Name)
			if !ok {
				continue
			}
			commandCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			if _, err := client.APIWithTimeout(commandCtx, 45*time.Second, "reloadxml"); err != nil {
				cancel()
				failed = true
				r.logger.Warn("gateway reloadxml failed", "node", stats.Name, "error", err)
				continue
			}
			for gateway := range gateways {
				if _, err := client.APIWithTimeout(commandCtx, 45*time.Second,
					"sofia profile "+profile+" killgw "+gateway); err != nil {
					failed = true
					r.logger.Warn("gateway kill failed", "node", stats.Name, "gateway", gateway, "error", err)
				}
			}
			if _, err := client.APIWithTimeout(commandCtx, 45*time.Second,
				"sofia profile "+profile+" rescan"); err != nil {
				failed = true
				r.logger.Warn("gateway rescan failed", "node", stats.Name, "error", err)
			}
			cancel()
		}
		if failed {
			r.scheduleRetry(profile, gateways)
		} else {
			// A successful pass resets the consecutive-failure budget so a
			// later unrelated transient error still gets retries.
			r.resetRetries(profile)
		}
		result := "success"
		if failed {
			result = "failure"
		}
		metrics.Counter("gateway_reload_total", map[string]string{
			"profile": profile,
			"result":  result,
		}).Add(1)
	}
}

// scheduleRetry re-enqueues a gateway reload after a transient FreeSWITCH
// failure. takePending already cleared the request, so without this a failed
// reloadxml/rescan would be lost until the next admin write.
func (r *GatewayReloader) scheduleRetry(profile string, gateways map[string]struct{}) {
	if r == nil || r.closed.Load() {
		return
	}
	if profile == "" {
		profile = "default"
	}
	r.retryMutex.Lock()
	r.retries[profile]++
	attempt := r.retries[profile]
	r.retryMutex.Unlock()
	if attempt > gatewayReloadMaxRetries {
		r.logger.Warn("gateway reload retries exhausted",
			"profile", profile, "attempts", attempt-1)
		return
	}
	metrics.Counter("gateway_reload_retries_total", map[string]string{"profile": profile}).Add(1)
	retryGateways := make(map[string]struct{}, len(gateways))
	for gateway := range gateways {
		retryGateways[gateway] = struct{}{}
	}
	time.AfterFunc(gatewayReloadRetryDelay, func() {
		r.enqueue(gatewayReloadRequest{profile: profile})
		for gateway := range retryGateways {
			r.enqueue(gatewayReloadRequest{profile: profile, gateway: gateway})
		}
	})
}
