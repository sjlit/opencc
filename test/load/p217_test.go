//go:build load

package load

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type loadResult struct {
	status  int
	latency time.Duration
	err     error
}

func TestP217SimpleCalls(t *testing.T) {
	cfg := loadConfig(t)
	client := newAPIClient(cfg)
	ctx := context.Background()
	client.waitActiveCallsZero(ctx, t, 10*time.Second)
	client.waitChannelsZero(ctx, t, cfg.node, 10*time.Second)

	if err := client.ensureFlow(ctx, cfg.domain, "p217-simple", "p217 simple load", []flowNode{
		{ID: "sleep", Runable: "sleep", Args: map[string]any{"seconds": 5}, Nexts: []flowNext{{Result: "@success", Target: "hangup"}}},
		{ID: "hangup", Runable: "hangup", Args: map[string]any{"cause": "NORMAL_CLEARING"}},
	}); err != nil {
		t.Fatalf("ensure simple flow: %v", err)
	}
	restore := overrideRoute(t, ctx, client, cfg, "p217-simple")
	defer restore()

	counts := []int{10}
	if cfg.count != 10 {
		counts = append(counts, cfg.count)
	}
	for _, count := range counts {
		t.Run(fmt.Sprintf("%d_calls", count), func(t *testing.T) {
			runSimpleLoad(t, ctx, client, cfg, count)
		})
	}
}

func runSimpleLoad(t *testing.T, ctx context.Context, client *apiClient, cfg config, count int) {
	t.Helper()
	client.waitActiveCallsZero(ctx, t, 10*time.Second)

	var maxActive atomic.Int64
	stopPoll := make(chan struct{})
	var pollWG sync.WaitGroup
	pollWG.Add(1)
	go func() {
		defer pollWG.Done()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPoll:
				return
			case <-ticker.C:
				if status, err := client.status(ctx); err == nil {
					for {
						current := maxActive.Load()
						if int64(status.ActiveCalls) <= current || maxActive.CompareAndSwap(current, int64(status.ActiveCalls)) {
							break
						}
					}
				}
			}
		}
	}()

	start := time.Now()
	results := runOriginateLoad(ctx, client, cfg, count, "p217simple")
	close(stopPoll)
	pollWG.Wait()

	accepted := 0
	latencies := make([]time.Duration, 0, len(results))
	var failures []loadResult
	for _, result := range results {
		latencies = append(latencies, result.latency)
		if result.err == nil && result.status == 202 {
			accepted++
			continue
		}
		failures = append(failures, result)
	}
	minAccepted := count
	if count >= 100 {
		minAccepted = count - count/100
	}
	if accepted < minAccepted {
		t.Fatalf("accepted %d/%d calls (min %d); first failures: %+v", accepted, count, minAccepted, firstFailures(failures))
	}
	if maxActive.Load() == 0 {
		t.Fatal("no active calls observed during load")
	}
	p95 := percentile(latencies, 0.95)
	t.Logf("simple load: accepted=%d/%d max_active=%d p95=%s", accepted, count, maxActive.Load(), p95)

	client.waitActiveCallsZero(ctx, t, 60*time.Second)
	client.waitChannelsZero(ctx, t, cfg.node, 10*time.Second)
	client.waitForCDR(ctx, t, cfg, "p217simple", start, accepted)
}

func loadTestAgents() []string {
	raw := strings.TrimSpace(os.Getenv("OPENCC_LOADTEST_AGENTS"))
	if raw == "" {
		return []string{"1001", "1002"}
	}
	parts := strings.Split(raw, ",")
	agents := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			agents = append(agents, trimmed)
		}
	}
	if len(agents) == 0 {
		return []string{"1001", "1002"}
	}
	return agents
}

func TestP217QueueAgentBusy(t *testing.T) {
	cfg := loadConfig(t)
	client := newAPIClient(cfg)
	ctx := context.Background()
	client.waitActiveCallsZero(ctx, t, 10*time.Second)
	client.waitChannelsZero(ctx, t, cfg.node, 10*time.Second)
	if _, supported, err := client.channelCount(ctx, cfg.node); err != nil {
		t.Fatalf("query channels: %v", err)
	} else if !supported {
		t.Skip("debug ESL API is required for queue cleanup")
	}

	agents := loadTestAgents()
	closed := false
	defer func() {
		if closed {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.deleteQueue(cleanupCtx, cfg.domain, "p217-support")
		_ = client.hangupAll(cleanupCtx, cfg.node)
		client.waitActiveCallsZero(cleanupCtx, t, 30*time.Second)
		_ = client.hangupAll(cleanupCtx, cfg.node)
		client.waitChannelsZero(cleanupCtx, t, cfg.node, 10*time.Second)
		for _, extension := range agents {
			_ = client.agentLogout(cleanupCtx, cfg.domain, extension)
		}
	}()

	if err := client.ensureFlow(ctx, cfg.domain, "p217-queue", "p217 queue load", []flowNode{
		{ID: "queue", Runable: "queue", Args: map[string]any{"queue_name": "p217-support"}, Nexts: []flowNext{
			{Result: "@timeout", Target: "hangup"},
			{Result: "@overflow", Target: "hangup"},
			{Result: "@error", Target: "hangup"},
		}},
		{ID: "hangup", Runable: "hangup", Args: map[string]any{"cause": "NORMAL_CLEARING"}},
	}); err != nil {
		t.Fatalf("ensure queue flow: %v", err)
	}
	if err := client.ensureQueue(ctx, cfg.domain, "p217-support", agents); err != nil {
		t.Fatalf("ensure queue: %v", err)
	}
	for _, extension := range agents {
		if err := client.agentLogin(ctx, cfg.domain, extension); err != nil {
			if errors.Is(err, errAgentNotRegistered) {
				t.Skipf("agent %s is not registered; start pjsua first", extension)
			}
			t.Fatalf("login agent %s: %v", extension, err)
		}
	}
	restore := overrideRoute(t, ctx, client, cfg, "p217-queue")
	defer restore()

	const callers = 4
	start := time.Now()
	results := runOriginateLoad(ctx, client, cfg, callers, "p217queue")
	accepted := 0
	for _, result := range results {
		if result.err == nil && result.status == 202 {
			accepted++
		}
	}
	if accepted != callers {
		t.Fatalf("accepted %d/%d queue calls", accepted, callers)
	}

	deadline := time.Now().Add(15 * time.Second)
	var state queueState
	for time.Now().Before(deadline) {
		var err error
		state, err = client.queueState(ctx, cfg.domain, "p217-support")
		if err == nil && state.AssignedAgents == 2 && state.WaitingCalls == callers-2 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if state.AssignedAgents != 2 || state.WaitingCalls != callers-2 {
		t.Fatalf("unexpected queue state: %+v", state)
	}
	if state.Agents.Busy != 2 || state.Agents.Available != 0 {
		t.Fatalf("unexpected agent counts: %+v", state.Agents)
	}
	t.Logf("queue state: waiting=%d assigned=%d agents=%+v stats=%+v", state.WaitingCalls, state.AssignedAgents, state.Agents, state.Stats)

	if err := client.deleteQueue(ctx, cfg.domain, "p217-support"); err != nil {
		t.Fatalf("delete queue: %v", err)
	}
	if err := client.hangupAll(ctx, cfg.node); err != nil {
		t.Fatalf("hangup all: %v", err)
	}
	client.waitActiveCallsZero(ctx, t, 30*time.Second)
	if err := client.hangupAll(ctx, cfg.node); err != nil {
		t.Fatalf("hangup all after drain: %v", err)
	}
	client.waitChannelsZero(ctx, t, cfg.node, 10*time.Second)
	client.waitForQueueCDR(ctx, t, cfg, "p217queue", start, callers)
	for _, extension := range agents {
		if err := client.agentLogout(ctx, cfg.domain, extension); err != nil {
			t.Fatalf("logout agent %s: %v", extension, err)
		}
	}
	closed = true
}

func runOriginateLoad(ctx context.Context, client *apiClient, cfg config, count int, caller string) []loadResult {
	jobs := make(chan int)
	results := make(chan loadResult, count)
	var wg sync.WaitGroup
	for i := 0; i < cfg.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range jobs {
				requestCtx, cancel := context.WithTimeout(ctx, cfg.timeout)
				status, latency, err := client.originate(requestCtx, cfg.domain, cfg.node, caller)
				cancel()
				results <- loadResult{status: status, latency: latency, err: err}
			}
		}()
	}

	var ticker *time.Ticker
	if cfg.rate > 0 {
		ticker = time.NewTicker(time.Second / time.Duration(cfg.rate))
		defer ticker.Stop()
	}
	for i := 0; i < count; i++ {
		if ticker != nil {
			<-ticker.C
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	close(results)

	collected := make([]loadResult, 0, count)
	for result := range results {
		collected = append(collected, result)
	}
	return collected
}

func firstFailures(results []loadResult) []loadResult {
	if len(results) > 3 {
		return results[:3]
	}
	return results
}

func percentile(values []time.Duration, p float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted)-1) * p)
	return sorted[index]
}

func overrideRoute(t *testing.T, ctx context.Context, client *apiClient, cfg config, flowID string) func() {
	t.Helper()
	previous, err := client.getRoute(ctx, cfg.domain, "9999")
	if err != nil {
		t.Fatalf("read existing route: %v", err)
	}
	if err := client.setRoute(ctx, cfg.domain, "9999", flowID); err != nil {
		t.Fatalf("override route: %v", err)
	}
	return func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if previous != nil {
			restoreRoute := *previous
			restoreRoute.Revision = 0 // re-read the current revision after the override
			if err := client.setRouteVersion(cleanupCtx, cfg.domain, restoreRoute); err != nil {
				t.Logf("restore route 9999: %v", err)
			}
			return
		}
		if err := client.deleteRoute(cleanupCtx, cfg.domain, "9999"); err != nil {
			t.Logf("delete test route 9999: %v", err)
		}
	}
}
