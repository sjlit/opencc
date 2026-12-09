package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

type gatewayReloadRequest struct {
	profile string
	gateway string
}

// GatewayReloader coalesces trunk changes and applies them to FreeSWITCH in the
// background. reloadxml + sofia rescan can take longer than an HTTP write
// timeout, so callers only enqueue work.
type GatewayReloader struct {
	nodes  *esl.NodeManager
	logger *slog.Logger
	queue  chan gatewayReloadRequest
}

func NewGatewayReloader(nodes *esl.NodeManager, logger *slog.Logger) *GatewayReloader {
	if logger == nil {
		logger = slog.Default()
	}
	return &GatewayReloader{
		nodes:  nodes,
		logger: logger,
		queue:  make(chan gatewayReloadRequest, 64),
	}
}

func (r *GatewayReloader) RequestGateway(profile string) {
	r.enqueue(gatewayReloadRequest{profile: profile})
}

func (r *GatewayReloader) RequestKillGateway(profile, gateway string) {
	r.enqueue(gatewayReloadRequest{profile: profile, gateway: gateway})
}

func (r *GatewayReloader) enqueue(req gatewayReloadRequest) {
	if r == nil {
		return
	}
	select {
	case r.queue <- req:
	default:
		r.logger.Warn("gateway reload queue full, request dropped", "profile", req.profile, "gateway", req.gateway)
	}
}

func (r *GatewayReloader) Run(ctx context.Context) {
	if r == nil || r.nodes == nil {
		return
	}
	var timer *time.Timer
	var timerC <-chan time.Time
	pending := make(map[string]map[string]struct{})
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case req := <-r.queue:
			profile := req.profile
			if profile == "" {
				profile = "default"
			}
			if pending[profile] == nil {
				pending[profile] = make(map[string]struct{})
			}
			if req.gateway != "" {
				pending[profile][req.gateway] = struct{}{}
			}
			if timer == nil {
				timer = time.NewTimer(2 * time.Second)
				timerC = timer.C
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(2 * time.Second)
			}
		case <-timerC:
			r.apply(ctx, pending)
			pending = make(map[string]map[string]struct{})
			timer = nil
			timerC = nil
		}
	}
}

func (r *GatewayReloader) apply(ctx context.Context, pending map[string]map[string]struct{}) {
	for profile, gateways := range pending {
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
				r.logger.Warn("gateway reloadxml failed", "node", stats.Name, "error", err)
				continue
			}
			for gateway := range gateways {
				if _, err := client.APIWithTimeout(commandCtx, 45*time.Second,
					"sofia profile "+profile+" killgw "+gateway); err != nil {
					r.logger.Warn("gateway kill failed", "node", stats.Name, "gateway", gateway, "error", err)
				}
			}
			if _, err := client.APIWithTimeout(commandCtx, 45*time.Second,
				"sofia profile "+profile+" rescan"); err != nil {
				r.logger.Warn("gateway rescan failed", "node", stats.Name, "error", err)
			}
			cancel()
		}
	}
}
