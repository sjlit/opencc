package gatewayreload

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/routing"
)

var (
	gatewayDebounceDelay = 500 * time.Millisecond
	gatewayRetryInitial  = time.Second
	gatewayRetryMax      = 30 * time.Second
	gatewayPendingRetry  = time.Second
)

const gatewayCommandTimeout = 45 * time.Second

type gatewayKey struct {
	profile string
	gateway string
}

func gatewayKeyFor(trunk routing.Trunk) gatewayKey {
	profile := strings.TrimSpace(trunk.Profile)
	if profile == "" {
		profile = "default"
	}
	return gatewayKey{profile: profile, gateway: strings.TrimSpace(trunk.GatewayName)}
}

func gatewayMap(gateways []routing.Trunk) map[gatewayKey]routing.Trunk {
	result := make(map[gatewayKey]routing.Trunk, len(gateways))
	for _, trunk := range gateways {
		key := gatewayKeyFor(trunk)
		if key.gateway == "" {
			continue
		}
		result[key] = trunk
	}
	return result
}

// GatewayReloader reconciles the desired peer/register gateway set from the
// config controller to every ready FreeSWITCH node. It owns retries, stale
// gateway cleanup and the applied generation exposed by /system/config/status.
type GatewayReloader struct {
	nodes  *esl.NodeManager
	logger *slog.Logger

	mu                  sync.Mutex
	ready               func(node string) bool
	desiredGen          uint64
	desired             map[gatewayKey]routing.Trunk
	nodeApplied         map[string]map[gatewayKey]routing.Trunk
	nodeAppliedGen      map[string]uint64
	nodeForce           map[string]bool
	appliedGen          uint64
	lastAttemptAt       time.Time
	lastSuccessAt       time.Time
	lastError           string
	consecutiveFailures int

	wake   chan struct{}
	closed atomic.Bool
}

func NewGatewayReloader(nodes *esl.NodeManager, logger *slog.Logger) *GatewayReloader {
	if logger == nil {
		logger = slog.Default()
	}
	return &GatewayReloader{
		nodes:          nodes,
		logger:         logger,
		desired:        make(map[gatewayKey]routing.Trunk),
		nodeApplied:    make(map[string]map[gatewayKey]routing.Trunk),
		nodeAppliedGen: make(map[string]uint64),
		nodeForce:      make(map[string]bool),
		wake:           make(chan struct{}, 1),
	}
}

// SetReadyCheck installs the node recovery readiness predicate. Without it,
// gateway reconciliation only requires an ESL connection.
func (r *GatewayReloader) SetReadyCheck(fn func(node string) bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ready = fn
	r.mu.Unlock()
}

// NotifyNodeReady forces a full gateway rescan on a node that just completed
// recovery. It catches changes made while the node was down and stale gateways
// left over from an earlier process.
func (r *GatewayReloader) NotifyNodeReady(node string) {
	if r == nil || node == "" || r.closed.Load() {
		return
	}
	r.mu.Lock()
	r.nodeForce[node] = true
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// SetDesired replaces the desired gateway set. Calls are non-blocking; the
// Run worker computes diffs against each node's last applied set and retries
// until all ready nodes converge.
func (r *GatewayReloader) SetDesired(gen uint64, gateways []routing.Trunk) {
	if r == nil || r.closed.Load() {
		return
	}
	desired := gatewayMap(gateways)
	r.mu.Lock()
	if gen < r.desiredGen {
		r.mu.Unlock()
		return
	}
	r.desiredGen = gen
	r.desired = desired
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Status reports the latest applied generation and error state.
func (r *GatewayReloader) Status() configstate.GatewayStatus {
	if r == nil {
		return configstate.GatewayStatus{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return configstate.GatewayStatus{
		DesiredGeneration:   r.desiredGen,
		AppliedGeneration:   r.appliedGen,
		Pending:             r.desiredGen > r.appliedGen || r.lastError != "",
		LastAttemptAt:       r.lastAttemptAt,
		LastSuccessAt:       r.lastSuccessAt,
		LastError:           r.lastError,
		ConsecutiveFailures: r.consecutiveFailures,
	}
}

// Close prevents new work from being scheduled.
func (r *GatewayReloader) Close() {
	if r == nil {
		return
	}
	r.closed.Store(true)
}

func (r *GatewayReloader) snapshotDesired() (uint64, map[gatewayKey]routing.Trunk) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.desiredGen, cloneGatewayMap(r.desired)
}

func cloneGatewayMap(src map[gatewayKey]routing.Trunk) map[gatewayKey]routing.Trunk {
	dst := make(map[gatewayKey]routing.Trunk, len(src))
	for key, trunk := range src {
		dst[key] = trunk
	}
	return dst
}

func (r *GatewayReloader) nodeReady(node string) bool {
	r.mu.Lock()
	check := r.ready
	r.mu.Unlock()
	if check != nil {
		return check(node)
	}
	client, ok := r.nodes.Get(node)
	return ok && client != nil && client.Connected()
}

func (r *GatewayReloader) nodeState(node string) (applied map[gatewayKey]routing.Trunk, gen uint64, force bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	applied = cloneGatewayMap(r.nodeApplied[node])
	return applied, r.nodeAppliedGen[node], r.nodeForce[node]
}

func (r *GatewayReloader) setNodeApplied(node string, gen uint64, desired map[gatewayKey]routing.Trunk) {
	r.mu.Lock()
	r.nodeApplied[node] = cloneGatewayMap(desired)
	r.nodeAppliedGen[node] = gen
	r.nodeForce[node] = false
	r.mu.Unlock()
}

func (r *GatewayReloader) setNodeGeneration(node string, gen uint64) {
	r.mu.Lock()
	r.nodeAppliedGen[node] = gen
	r.nodeForce[node] = false
	r.mu.Unlock()
}

func (r *GatewayReloader) recomputeAppliedGen(nodeNames []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(nodeNames) == 0 {
		r.appliedGen = 0
		return
	}
	min := r.nodeAppliedGen[nodeNames[0]]
	for _, name := range nodeNames[1:] {
		if gen := r.nodeAppliedGen[name]; gen < min {
			min = gen
		}
	}
	r.appliedGen = min
}

func (r *GatewayReloader) markSuccess() {
	r.mu.Lock()
	r.lastSuccessAt = time.Now()
	r.lastError = ""
	r.consecutiveFailures = 0
	r.mu.Unlock()
}

// Run applies desired gateway changes until ctx is cancelled.
func (r *GatewayReloader) Run(ctx context.Context) {
	if r == nil || r.nodes == nil {
		return
	}
	delay := gatewayRetryInitial
	for {
		if !r.waitWakeDebounced(ctx) {
			return
		}
		for {
			if r.closed.Load() {
				return
			}
			gen, desired := r.snapshotDesired()
			if gen == 0 {
				break
			}
			allApplied, err := r.reconcile(ctx, gen, desired)
			if err != nil {
				r.recordFailure(err)
				if !r.waitRetry(ctx, delay) {
					return
				}
				if delay < gatewayRetryMax {
					delay *= 2
					if delay > gatewayRetryMax {
						delay = gatewayRetryMax
					}
				}
				continue
			}
			if !allApplied {
				if !r.waitRetry(ctx, gatewayPendingRetry) {
					return
				}
				continue
			}
			r.markSuccess()
			delay = gatewayRetryInitial
			r.mu.Lock()
			more := r.desiredGen > r.appliedGen
			r.mu.Unlock()
			if more {
				continue
			}
			break
		}
	}
}

func (r *GatewayReloader) waitWakeDebounced(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-r.wake:
	}
	timer := time.NewTimer(gatewayDebounceDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-r.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(gatewayDebounceDelay)
		case <-timer.C:
			return true
		}
	}
}

func (r *GatewayReloader) waitRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case <-r.wake:
		return true
	}
}

func (r *GatewayReloader) recordFailure(err error) {
	r.mu.Lock()
	r.lastAttemptAt = time.Now()
	r.lastError = err.Error()
	r.consecutiveFailures++
	r.mu.Unlock()
	if r.logger != nil {
		r.logger.Warn("gateway reconcile failed", "error", err)
	}
}

// reconcile applies desired to every ready node. Nodes that are not ready are
// left pending and retried; per-node applied state prevents re-running the
// same commands on already converged nodes.
func (r *GatewayReloader) reconcile(
	ctx context.Context,
	gen uint64,
	desired map[gatewayKey]routing.Trunk,
) (bool, error) {
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("gateway_reload_duration_seconds", nil, time.Since(started))
	}()
	stats := r.nodes.Stats()
	if len(stats) == 0 {
		return false, errors.New("no configured FreeSWITCH node available for gateway reconcile")
	}
	r.mu.Lock()
	r.lastAttemptAt = time.Now()
	r.mu.Unlock()

	nodeNames := make([]string, 0, len(stats))
	var firstErr error
	outcomes := make(map[string]*profileOutcome)
	mark := func(profile string, failed bool) {
		if profile == "" {
			profile = "default"
		}
		outcome := outcomes[profile]
		if outcome == nil {
			outcome = &profileOutcome{}
			outcomes[profile] = outcome
		}
		outcome.attempted = true
		if failed {
			outcome.failed = true
		}
	}
	for _, stats := range stats {
		nodeNames = append(nodeNames, stats.Name)
		client, ok := r.nodes.Get(stats.Name)
		if !ok || client == nil || !client.Connected() || !r.nodeReady(stats.Name) {
			continue
		}
		applied, _, force := r.nodeState(stats.Name)
		profiles, kill := planNodeGatewayChanges(desired, applied, force)
		if !force && len(profiles) == 0 && len(kill) == 0 {
			r.setNodeGeneration(stats.Name, gen)
			continue
		}
		if force || len(profiles) > 0 || len(kill) > 0 {
			actual, err := queryNodeGateways(ctx, client)
			if err != nil {
				markFailedProfiles(profiles, desired, mark)
				if firstErr == nil {
					firstErr = fmt.Errorf("node %s list gateways: %w", stats.Name, err)
				}
				continue
			}
			addStaleGateways(actual, desired, applied, kill, profiles)
		}
		if len(profiles) == 0 && len(kill) == 0 {
			r.setNodeGeneration(stats.Name, gen)
			continue
		}
		failedProfiles, err := r.applyNode(ctx, client, profiles, kill)
		for profile := range profiles {
			mark(profile, failedProfiles[profile])
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		r.setNodeApplied(stats.Name, gen, desired)
	}
	r.recomputeAppliedGen(nodeNames)
	emitGatewayMetrics(outcomes)
	if firstErr != nil {
		return false, firstErr
	}
	for _, name := range nodeNames {
		r.mu.Lock()
		applied := r.nodeAppliedGen[name]
		r.mu.Unlock()
		if applied < gen {
			return false, nil
		}
	}
	return true, nil
}

type profileOutcome struct {
	attempted bool
	failed    bool
}

func markFailedProfiles(
	profiles map[string]bool,
	desired map[gatewayKey]routing.Trunk,
	mark func(string, bool),
) {
	for profile := range profiles {
		mark(profile, true)
	}
	if len(profiles) == 0 {
		for key := range desired {
			mark(key.profile, true)
		}
	}
}

func emitGatewayMetrics(outcomes map[string]*profileOutcome) {
	profiles := make([]string, 0, len(outcomes))
	for profile := range outcomes {
		profiles = append(profiles, profile)
	}
	sort.Strings(profiles)
	for _, profile := range profiles {
		outcome := outcomes[profile]
		if !outcome.attempted {
			continue
		}
		result := "success"
		if outcome.failed {
			result = "failure"
			metrics.Counter("gateway_reload_retries_total", map[string]string{"profile": profile}).Add(1)
		}
		metrics.Counter("gateway_reload_total", map[string]string{"profile": profile, "result": result}).Add(1)
	}
}

func planNodeGatewayChanges(
	desired map[gatewayKey]routing.Trunk,
	applied map[gatewayKey]routing.Trunk,
	force bool,
) (profiles map[string]bool, kill map[string]map[string]struct{}) {
	profiles = make(map[string]bool)
	kill = make(map[string]map[string]struct{})
	addKill := func(key gatewayKey) {
		if kill[key.profile] == nil {
			kill[key.profile] = make(map[string]struct{})
		}
		kill[key.profile][key.gateway] = struct{}{}
		profiles[key.profile] = true
	}
	for key, old := range applied {
		next, ok := desired[key]
		if ok && reflect.DeepEqual(old, next) {
			continue
		}
		addKill(key)
	}
	for key, next := range desired {
		old, ok := applied[key]
		if ok && reflect.DeepEqual(old, next) {
			continue
		}
		profiles[key.profile] = true
	}
	if force {
		for key := range desired {
			profiles[key.profile] = true
		}
		for key := range applied {
			profiles[key.profile] = true
		}
	}
	return profiles, kill
}

func addStaleGateways(
	actual map[gatewayKey]struct{},
	desired map[gatewayKey]routing.Trunk,
	applied map[gatewayKey]routing.Trunk,
	kill map[string]map[string]struct{},
	profiles map[string]bool,
) {
	managed := map[string]bool{"default": true}
	for key := range desired {
		managed[key.profile] = true
	}
	for key := range applied {
		managed[key.profile] = true
	}
	for key := range kill {
		managed[key] = true
	}
	for key := range actual {
		if !managed[key.profile] {
			continue
		}
		if _, ok := desired[key]; ok {
			continue
		}
		if kill[key.profile] == nil {
			kill[key.profile] = make(map[string]struct{})
		}
		kill[key.profile][key.gateway] = struct{}{}
		profiles[key.profile] = true
	}
}

func (r *GatewayReloader) applyNode(
	ctx context.Context,
	client *esl.Client,
	profiles map[string]bool,
	kill map[string]map[string]struct{},
) (map[string]bool, error) {
	failedProfiles := make(map[string]bool)
	profileNames := make([]string, 0, len(profiles))
	for profile := range profiles {
		profileNames = append(profileNames, profile)
	}
	sort.Strings(profileNames)

	commandCtx, cancel := context.WithTimeout(ctx, gatewayCommandTimeout)
	defer cancel()
	if _, err := client.APIWithTimeout(commandCtx, gatewayCommandTimeout, "reloadxml"); err != nil {
		for _, profile := range profileNames {
			failedProfiles[profile] = true
		}
		return failedProfiles, fmt.Errorf("node %s reloadxml: %w", client.Name(), err)
	}
	var firstErr error
	for _, profile := range profileNames {
		killNames := make([]string, 0, len(kill[profile]))
		for gateway := range kill[profile] {
			killNames = append(killNames, gateway)
		}
		sort.Strings(killNames)
		for _, gateway := range killNames {
			cmd := "sofia profile " + profile + " killgw " + gateway
			if _, err := client.APIWithTimeout(commandCtx, gatewayCommandTimeout, cmd); err != nil && !isGatewayGoneError(err) {
				failedProfiles[profile] = true
				if firstErr == nil {
					firstErr = fmt.Errorf("node %s killgw %s/%s: %w", client.Name(), profile, gateway, err)
				}
			}
		}
		if _, err := client.APIWithTimeout(commandCtx, gatewayCommandTimeout,
			"sofia profile "+profile+" rescan"); err != nil {
			failedProfiles[profile] = true
			if firstErr == nil {
				firstErr = fmt.Errorf("node %s rescan %s: %w", client.Name(), profile, err)
			}
		}
	}
	return failedProfiles, firstErr
}

func queryNodeGateways(ctx context.Context, client *esl.Client) (map[gatewayKey]struct{}, error) {
	commandCtx, cancel := context.WithTimeout(ctx, gatewayCommandTimeout)
	defer cancel()
	output, err := client.APIWithTimeout(commandCtx, gatewayCommandTimeout, "sofia status gateway")
	if err != nil {
		return nil, err
	}
	return parseGatewayStatus(output), nil
}

func parseGatewayStatus(output string) map[gatewayKey]struct{} {
	result := make(map[gatewayKey]struct{})
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "===") || strings.Contains(line, "Profile::Gateway-Name") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		first := fields[0]
		idx := strings.Index(first, "::")
		if idx <= 0 || idx+2 >= len(first) {
			continue
		}
		profile := strings.TrimSpace(first[:idx])
		gateway := strings.TrimSpace(first[idx+2:])
		if profile == "" || gateway == "" {
			continue
		}
		result[gatewayKey{profile: profile, gateway: gateway}] = struct{}{}
	}
	return result
}

func isGatewayGoneError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "no such gateway") ||
		strings.Contains(text, "gateway not found") ||
		strings.Contains(text, "not found")
}
