package store

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"fmt"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/ivr"
)

func TestConfigSnapshotManager(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := "snapshot-test.example.com"
	cleanupTrunkTest(t, st, domain)
	t.Cleanup(func() { cleanupTrunkTest(t, st, domain) })

	if err := st.Devices().CreateDevice(ctx, Device{
		Domain: domain, Number: "1001", Password: "pwd",
		CallTimeout: 30, UserContext: "default", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Trunks().CreateTrunk(ctx, Trunk{
		Domain: domain, Name: "peer", TrunkMode: TrunkModePeer,
		Proxy: "192.0.2.10:5060", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Trunks().CreateTrunk(ctx, Trunk{
		Domain: domain, Name: "remote", TrunkMode: TrunkModeRemoteRegister,
		RegisterUser: "gw1", RegisterPassword: "pwd", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.OutboundRoutes().CreateOutboundRoute(ctx, OutboundRoute{
		Domain: domain, Name: "nine", Priority: 10, MatchPrefix: "9",
		StripDigits: 1, TrunkName: "peer", CallerIDMode: "trunk", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	manager := st.SnapshotManager()
	if err := manager.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot := manager.Current()
	if snapshot == nil {
		t.Fatal("snapshot is nil")
	}
	if got := snapshot.ListDevices(domain); len(got) != 1 || got[0].Number != "1001" {
		t.Fatalf("devices = %+v", got)
	}
	if got, err := snapshot.GetRemoteRegister(domain, "gw1"); err != nil || got.Name != "remote" {
		t.Fatalf("remote trunk = %+v err = %v", got, err)
	}
	route, trunk, err := snapshot.LookupOutbound(domain, "90123")
	if err != nil {
		t.Fatal(err)
	}
	if route.Name != "nine" || trunk.Name != "peer" {
		t.Fatalf("lookup = %+v %+v", route, trunk)
	}
	status := manager.Status()
	if status.Generation != 1 || status.Devices == 0 || status.Trunks == 0 || status.OutboundRoutes == 0 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Stale || status.LastError != "" || status.LastAttemptAt.IsZero() {
		t.Fatalf("unexpected reload status: %+v", status)
	}
	if profiles := snapshot.GatewayProfiles(); len(profiles) != 1 || profiles[0] != "default" {
		t.Fatalf("gateway profiles = %v", profiles)
	}
	if err := manager.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if generation := manager.Current().Generation; generation != 2 {
		t.Fatalf("generation after second reload = %d", generation)
	}
}

func TestSnapshotManagerTracksReloadFailures(t *testing.T) {
	manager := &SnapshotManager{dirty: make(chan struct{}, 1)}
	manager.recordFailure(errors.New("database is down"))
	status := manager.Status()
	if !status.Stale || status.ConsecutiveFailures != 1 || status.LastError != "database is down" {
		t.Fatalf("unexpected failure status: %+v", status)
	}
	manager.recordSuccess()
	status = manager.Status()
	if status.Stale || status.ConsecutiveFailures != 0 || status.LastError != "" {
		t.Fatalf("unexpected success status: %+v", status)
	}
}

func TestSnapshotManagerRecoveryUsesFailureBase(t *testing.T) {
	manager := &SnapshotManager{dirty: make(chan struct{}, 1)}
	base := &ConfigSnapshot{Generation: 1}
	manager.current.Store(base)
	manager.recordFailure(errors.New("database is down"))

	current := &ConfigSnapshot{Generation: 2}
	manager.current.Store(current)

	type result struct {
		base    *ConfigSnapshot
		current *ConfigSnapshot
	}
	got := make(chan result, 1)
	manager.SetOnRecover(func(b, c *ConfigSnapshot) {
		got <- result{base: b, current: c}
	})
	manager.recordSuccess()

	select {
	case value := <-got:
		if value.base != base || value.current != current {
			t.Fatalf("recovery got base=%p current=%p", value.base, value.current)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery callback was not invoked")
	}
}

func TestSnapshotManagerRecoverySurvivesPanic(t *testing.T) {
	manager := &SnapshotManager{dirty: make(chan struct{}, 1)}
	manager.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	base := &ConfigSnapshot{Generation: 1}
	manager.current.Store(base)
	manager.recordFailure(errors.New("database is down"))

	started := make(chan struct{})
	manager.SetOnRecover(func(_, _ *ConfigSnapshot) {
		close(started)
		panic("boom")
	})
	manager.recordSuccess()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("recovery callback was not invoked")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		manager.statusMu.RLock()
		restored := manager.recoveryBase == base
		recovering := manager.recovering
		manager.statusMu.RUnlock()
		if restored && !recovering {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("panic recovery did not restore the base and reset state")
}

func TestSnapshotManagerRecoveryCoalescesOverlappingRuns(t *testing.T) {
	manager := &SnapshotManager{dirty: make(chan struct{}, 1)}
	first := &ConfigSnapshot{Generation: 1}
	manager.current.Store(first)
	manager.recordFailure(errors.New("database is down"))

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	manager.SetOnRecover(func(_, _ *ConfigSnapshot) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
	})
	manager.recordSuccess()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first recovery callback was not invoked")
	}

	second := &ConfigSnapshot{Generation: 2}
	manager.current.Store(second)
	manager.recordFailure(errors.New("database is down again"))
	manager.recordSuccess()
	close(release)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if calls.Load() >= 2 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("recovery calls = %d, want at least 2", calls.Load())
}

func TestConfigSnapshotDerivedLists(t *testing.T) {
	snapshot := &ConfigSnapshot{
		gateways: []Trunk{
			{Name: "b", Profile: "edge"},
			{Name: "a", Profile: "default"},
			{Name: "c", Profile: "edge"},
		},
		queues: map[string]map[string]acd.QueueDefinition{
			"b.example.com": {"support": {Domain: "b.example.com", Name: "support"}},
			"a.example.com": {"sales": {Domain: "a.example.com", Name: "sales"}},
		},
	}
	profiles := snapshot.GatewayProfiles()
	if len(profiles) != 2 || profiles[0] != "default" || profiles[1] != "edge" {
		t.Fatalf("profiles = %v", profiles)
	}
	queues := snapshot.QueueDefinitions()
	if len(queues) != 2 || queues[0].Name != "sales" || queues[1].Name != "support" {
		t.Fatalf("queues = %+v", queues)
	}
}

func TestConfigSnapshotResolvesFlowActiveVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("flow-snapshot-%d.example.com", time.Now().UnixNano())
	flowID := "support"
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM flow_releases WHERE domain = ? AND flow_id = ?", domain, flowID)
		testExec(t, st, cleanupCtx, "DELETE FROM flows WHERE domain = ? AND flow_id = ?", domain, flowID)
	})

	flow := ivr.FlowDef{ID: flowID, Name: "support", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}}}
	if _, err := st.Flows().CreateFlow(ctx, domain, flow); err != nil {
		t.Fatal(err)
	}
	second, err := st.Flows().CreateFlowVersion(ctx, domain, flowID, flow)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Flows().PublishFlowVersion(ctx, domain, flowID, second.Version); err != nil {
		t.Fatal(err)
	}
	manager := st.SnapshotManager()
	if err := manager.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if version, ok := manager.ResolveFlowActive(ctx, domain, flowID); !ok || version != 2 {
		t.Fatalf("active version = %d, ok=%v, want 2", version, ok)
	}
	if version, ok := manager.Current().ActiveFlowVersion("default", "default"); !ok || version != 1 {
		t.Fatalf("default active version = %d, ok=%v, want 1", version, ok)
	}
}
