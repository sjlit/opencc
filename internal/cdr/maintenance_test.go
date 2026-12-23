package cdr

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeMaintenanceRepo struct {
	stale      []StaleCall
	listErr    error
	markErr    error
	markResult bool
	listed     bool
	before     time.Time
	marked     []string
}

func (f *fakeMaintenanceRepo) ListStaleCalls(_ context.Context, before time.Time, _ int) ([]StaleCall, error) {
	f.listed = true
	f.before = before
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.stale, nil
}

func (f *fakeMaintenanceRepo) MarkCallInterrupted(_ context.Context, node, callUUID string, _ time.Time, _ string) (bool, error) {
	if f.markErr != nil {
		return false, f.markErr
	}
	f.marked = append(f.marked, node+"/"+callUUID)
	return f.markResult, nil
}

type fakeChannelLister struct {
	channels map[string][]string
	ok       map[string]bool
}

func (f *fakeChannelLister) Channels(_ context.Context, node string) ([]string, bool) {
	if f.ok != nil {
		if value, exists := f.ok[node]; exists {
			return f.channels[node], value
		}
	}
	channels, exists := f.channels[node]
	return channels, exists
}

func testJanitor(repo MaintenanceRepository, channels ChannelLister) *Janitor {
	return NewJanitor(JanitorOptions{
		Repository: repo,
		Channels:   channels,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		StaleAfter: time.Hour,
		Interval:   time.Minute,
		Now:        func() time.Time { return time.Unix(1700000000, 0) },
	})
}

func TestJanitorMarksCallsMissingFromNode(t *testing.T) {
	repo := &fakeMaintenanceRepo{
		stale: []StaleCall{
			{Node: "fs1", CallID: "alive", StartedAt: time.Unix(1, 0)},
			{Node: "fs1", CallID: "gone", StartedAt: time.Unix(2, 0)},
			{Node: "fs2", CallID: "gone-2", StartedAt: time.Unix(3, 0)},
		},
		markResult: true,
	}
	channels := &fakeChannelLister{channels: map[string][]string{
		"fs1": {"alive"},
		"fs2": {},
	}}
	result, err := testJanitor(repo, channels).Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Scanned != 3 || result.Live != 1 || result.Marked != 2 || result.Errors != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if want := time.Unix(1700000000-3600, 0); !repo.before.Equal(want) {
		t.Fatalf("before = %v, want %v", repo.before, want)
	}
	marked := make(map[string]struct{}, len(repo.marked))
	for _, value := range repo.marked {
		marked[value] = struct{}{}
	}
	if len(marked) != 2 {
		t.Fatalf("marked = %v", repo.marked)
	}
	for _, want := range []string{"fs1/gone", "fs2/gone-2"} {
		if _, exists := marked[want]; !exists {
			t.Fatalf("marked = %v, missing %s", repo.marked, want)
		}
	}
}

func TestJanitorSkipsUnavailableNode(t *testing.T) {
	repo := &fakeMaintenanceRepo{
		stale:      []StaleCall{{Node: "fs1", CallID: "call-1"}},
		markResult: true,
	}
	channels := &fakeChannelLister{
		channels: map[string][]string{"fs1": {}},
		ok:       map[string]bool{"fs1": false},
	}
	result, err := testJanitor(repo, channels).Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Marked != 0 || len(repo.marked) != 0 {
		t.Fatalf("unexpected marks: %+v %v", result, repo.marked)
	}
}

func TestJanitorSkipsAlreadyFinalizedRace(t *testing.T) {
	repo := &fakeMaintenanceRepo{
		stale:      []StaleCall{{Node: "fs1", CallID: "call-1"}},
		markResult: false,
	}
	channels := &fakeChannelLister{channels: map[string][]string{"fs1": {}}}
	result, err := testJanitor(repo, channels).Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Marked != 0 || result.Errors != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestJanitorCountsMarkErrors(t *testing.T) {
	repo := &fakeMaintenanceRepo{
		stale:   []StaleCall{{Node: "fs1", CallID: "call-1"}},
		markErr: errors.New("db down"),
	}
	channels := &fakeChannelLister{channels: map[string][]string{"fs1": {}}}
	result, err := testJanitor(repo, channels).Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Errors != 1 || result.Marked != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestJanitorDisabledWithoutThreshold(t *testing.T) {
	repo := &fakeMaintenanceRepo{stale: []StaleCall{{Node: "fs1", CallID: "call-1"}}}
	janitor := NewJanitor(JanitorOptions{
		Repository: repo,
		Channels:   &fakeChannelLister{},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	result, err := janitor.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if repo.listed || result.Scanned != 0 {
		t.Fatalf("janitor should be disabled: %+v", result)
	}
}
