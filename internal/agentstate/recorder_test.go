package agentstate

import (
	"github.com/sjlit/opencc/internal/realtime/schema"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/reports"
)

type closedRecord struct {
	id      uint64
	endedAt time.Time
	reason  string
}

type fakeHistory struct {
	mu       sync.Mutex
	nextID   uint64
	created  []reports.StateInterval
	closed   []closedRecord
	touched  [][]uint64
	stale    int
	closeErr error
}

func (f *fakeHistory) CreateInterval(_ context.Context, row reports.StateInterval) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.created = append(f.created, row)
	return f.nextID, nil
}

func (f *fakeHistory) CloseInterval(_ context.Context, id uint64, endedAt time.Time, endReason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, closedRecord{id: id, endedAt: endedAt, reason: endReason})
	return nil
}

func (f *fakeHistory) TouchIntervals(_ context.Context, ids []uint64, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched = append(f.touched, append([]uint64(nil), ids...))
	return nil
}

func (f *fakeHistory) CloseStaleOpen(context.Context, string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(f.stale), nil
}

func (f *fakeHistory) DeleteClosedIntervalsBefore(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (f *fakeHistory) setCloseErr(err error) {
	f.mu.Lock()
	f.closeErr = err
	f.mu.Unlock()
}

func (f *fakeHistory) counts() (created, closed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created), len(f.closed)
}

func (f *fakeHistory) createdCopy() []reports.StateInterval {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]reports.StateInterval(nil), f.created...)
}

func (f *fakeHistory) closedCopy() []closedRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]closedRecord(nil), f.closed...)
}

func agentChange(t *testing.T, state schema.AgentState) schema.StateChange {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return schema.StateChange{Action: schema.ActionUpsert, Key: "1", UserID: state.UserID, Item: raw}
}

func newTestRecorder(history *fakeHistory, now *atomic.Int64) *StateRecorder {
	r := NewStateRecorder(history, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.now = func() time.Time { return time.Unix(0, now.Load()) }
	return r
}

func TestStateRecorderTransitionsAndShutdown(t *testing.T) {
	base := time.Unix(1700000000, 0).In(time.Local)
	var now atomic.Int64
	now.Store(base.UnixNano())
	history := &fakeHistory{}
	recorder := newTestRecorder(history, &now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		recorder.Run(ctx)
		close(done)
	}()
	waitUntil := func(created, closed int) {
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			c, cl := history.counts()
			if c >= created && cl >= closed {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	recorder.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		agentChange(t, schema.AgentState{UserID: 1, Domain: "example.com", ACDState: "available", Registered: true}),
	})
	waitUntil(1, 0)
	created := history.createdCopy()
	if len(created) != 1 || created[0].State != reports.StateIdle || !created[0].StartedAt.Equal(base) {
		t.Fatalf("created = %+v", created)
	}
	recorder.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		agentChange(t, schema.AgentState{UserID: 1, Domain: "example.com", ACDState: "available", Registered: true}),
	})
	time.Sleep(20 * time.Millisecond)
	if c, _ := history.counts(); c != 1 {
		t.Fatalf("duplicate state created interval: %d", c)
	}
	now.Store(base.Add(10 * time.Second).UnixNano())
	recorder.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		agentChange(t, schema.AgentState{UserID: 1, Domain: "example.com", ACDState: "paused", PauseReason: "break"}),
	})
	waitUntil(2, 1)
	created = history.createdCopy()
	closed := history.closedCopy()
	if len(closed) != 1 || closed[0].reason != "transition" || len(created) != 2 ||
		created[1].State != reports.StatePaused || created[1].PauseReason != "break" {
		t.Fatalf("transition closed=%+v created=%+v", closed, created)
	}
	cancel()
	<-done
	closed = history.closedCopy()
	if len(closed) < 2 || closed[len(closed)-1].reason != "shutdown" {
		t.Fatalf("shutdown close failed: %+v", closed)
	}
}

func TestStateRecorderRetriesFailedClose(t *testing.T) {
	base := time.Unix(1700000000, 0)
	var now atomic.Int64
	now.Store(base.UnixNano())
	history := &fakeHistory{closeErr: context.DeadlineExceeded}
	recorder := newTestRecorder(history, &now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		recorder.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	recorder.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		agentChange(t, schema.AgentState{UserID: 1, Domain: "example.com", ACDState: "available", Registered: true}),
	})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if c, _ := history.counts(); c >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	now.Store(base.Add(10 * time.Second).UnixNano())
	recorder.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		agentChange(t, schema.AgentState{UserID: 1, Domain: "example.com", ACDState: "paused", PauseReason: "break"}),
	})
	time.Sleep(50 * time.Millisecond)
	if c, _ := history.counts(); c != 1 {
		t.Fatalf("failed close must not create new interval: %d", c)
	}
	history.setCloseErr(nil)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c, _ := history.counts(); c >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c, cl := history.counts()
	if c != 2 || cl != 1 {
		t.Fatalf("retry did not transition: created=%d closed=%d", c, cl)
	}
}
