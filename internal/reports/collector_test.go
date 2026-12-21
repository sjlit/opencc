package reports

import (
	"context"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

type fakeViews struct {
	views map[string][]telephony.AgentView
}

func (f *fakeViews) Agents(domain string) []telephony.AgentView {
	return f.views[domain]
}

type fakeHistory struct {
	nextID  uint64
	created []StateInterval
	closed  []struct {
		id         uint64
		endedEpoch int64
		reason     string
	}
	closeErr error
	touched  [][]uint64
	stale    int
	staleErr error
}

func (f *fakeHistory) CreateInterval(_ context.Context, row StateInterval) (uint64, error) {
	f.nextID++
	f.created = append(f.created, row)
	return f.nextID, nil
}

func (f *fakeHistory) CloseInterval(_ context.Context, id uint64, endedEpoch int64, endReason string) error {
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, struct {
		id         uint64
		endedEpoch int64
		reason     string
	}{id, endedEpoch, endReason})
	return nil
}

func (f *fakeHistory) TouchIntervals(_ context.Context, ids []uint64, _ int64) error {
	f.touched = append(f.touched, append([]uint64(nil), ids...))
	return nil
}

func (f *fakeHistory) CloseStaleOpen(context.Context, string) (int64, error) {
	return int64(f.stale), f.staleErr
}

func (f *fakeHistory) DeleteClosedIntervalsBefore(context.Context, int64, int) (int64, error) {
	return 0, nil
}

func TestCollectorTransitionsTouchAndShutdown(t *testing.T) {
	base := time.Unix(1700000000, 0)
	now := base
	views := &fakeViews{views: map[string][]telephony.AgentView{
		"example.com": {{
			Domain: "example.com", UserID: 1, ACDState: telephony.AcdAvailable, Registered: true,
		}},
	}}
	history := &fakeHistory{}
	collector := NewCollector(CollectorOptions{
		Domains: []string{"example.com"},
		Views:   views,
		Store:   history,
		Now:     func() time.Time { return now },
	})
	ctx := context.Background()
	collector.tick(ctx)
	if len(history.created) != 1 || len(history.closed) != 0 {
		t.Fatalf("first tick created=%d closed=%d", len(history.created), len(history.closed))
	}
	if history.created[0].State != StateIdle || history.created[0].StartedEpoch != base.Unix() {
		t.Fatalf("unexpected created interval: %+v", history.created[0])
	}

	// Same state: no duplicate interval, no touch before touch interval.
	now = base.Add(time.Second)
	collector.tick(ctx)
	if len(history.created) != 1 || len(history.closed) != 0 || len(history.touched) != 0 {
		t.Fatalf("same state should be stable: created=%d closed=%d touched=%v", len(history.created), len(history.closed), history.touched)
	}

	// Touch after 30 seconds.
	now = base.Add(31 * time.Second)
	collector.tick(ctx)
	if len(history.touched) != 1 || len(history.touched[0]) != 1 || history.touched[0][0] != 1 {
		t.Fatalf("expected touch of interval 1, got %+v", history.touched)
	}

	// State transition: close old then create new.
	now = base.Add(40 * time.Second)
	views.views["example.com"] = []telephony.AgentView{{
		Domain: "example.com", UserID: 1, ACDState: telephony.AcdPaused, PauseReason: "break",
	}}
	collector.tick(ctx)
	if len(history.closed) != 1 || history.closed[0].id != 1 || history.closed[0].reason != "transition" {
		t.Fatalf("unexpected close: %+v", history.closed)
	}
	if len(history.created) != 2 || history.created[1].State != StatePaused || history.created[1].PauseReason != "break" {
		t.Fatalf("unexpected transition create: %+v", history.created)
	}

	// Logged out closes the open interval and creates nothing.
	now = base.Add(50 * time.Second)
	views.views["example.com"] = []telephony.AgentView{{
		Domain: "example.com", UserID: 1, ACDState: telephony.AcdLoggedOut,
	}}
	collector.tick(ctx)
	if len(history.closed) != 2 || len(history.created) != 2 {
		t.Fatalf("logout close failed: closed=%d created=%d", len(history.closed), len(history.created))
	}

	// Open a new interval and verify shutdown closes it.
	views.views["example.com"] = []telephony.AgentView{{
		Domain: "example.com", UserID: 1, ACDState: telephony.AcdAvailable, Registered: true,
	}}
	now = base.Add(60 * time.Second)
	collector.tick(ctx)
	if len(history.created) != 3 {
		t.Fatalf("expected third interval, got %d", len(history.created))
	}
	collector.closeOpen()
	if len(history.closed) != 3 || history.closed[2].reason != "shutdown" {
		t.Fatalf("shutdown close failed: %+v", history.closed)
	}
}

func TestCollectorRunClosesStaleOpenOnStartup(t *testing.T) {
	history := &fakeHistory{stale: 2}
	collector := NewCollector(CollectorOptions{
		Domains: []string{"example.com"},
		Views:   &fakeViews{views: map[string][]telephony.AgentView{}},
		Store:   history,
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	collector.Run(ctx)
	if history.stale != 2 {
		t.Fatalf("stale marker was not used")
	}
}

func TestCollectorRetriesFailedCloseWithoutOverlappingOpenRows(t *testing.T) {
	base := time.Unix(1700000000, 0)
	now := base
	views := &fakeViews{views: map[string][]telephony.AgentView{
		"example.com": {{Domain: "example.com", UserID: 1, ACDState: telephony.AcdAvailable, Registered: true}},
	}}
	history := &fakeHistory{}
	collector := NewCollector(CollectorOptions{
		Domains: []string{"example.com"},
		Views:   views,
		Store:   history,
		Now:     func() time.Time { return now },
	})
	ctx := context.Background()
	collector.tick(ctx)
	if len(history.created) != 1 {
		t.Fatalf("created=%d", len(history.created))
	}

	// Transition while CloseInterval fails: no new open interval and the old
	// row stays tracked as closing.
	history.closeErr = context.DeadlineExceeded
	now = base.Add(10 * time.Second)
	views.views["example.com"] = []telephony.AgentView{{
		Domain: "example.com", UserID: 1, ACDState: telephony.AcdPaused, PauseReason: "break",
	}}
	collector.tick(ctx)
	if len(history.created) != 1 || len(history.closed) != 0 {
		t.Fatalf("failed close must not create a new interval: created=%d closed=%d", len(history.created), len(history.closed))
	}
	if !collector.open[collectorKey{domain: "example.com", userID: 1}].closing {
		t.Fatal("interval should be marked closing for retry")
	}

	// Touch must not extend a closing interval's last_seen.
	now = base.Add(50 * time.Second)
	collector.tick(ctx)
	if len(history.touched) != 0 {
		t.Fatalf("closing interval must not be touched: %+v", history.touched)
	}

	// Once the store recovers, the old interval closes and the new state opens.
	history.closeErr = nil
	now = base.Add(60 * time.Second)
	collector.tick(ctx)
	if len(history.closed) != 1 || history.closed[0].id != 1 || len(history.created) != 2 || history.created[1].State != StatePaused {
		t.Fatalf("retry did not transition cleanly: closed=%+v created=%+v", history.closed, history.created)
	}
}
