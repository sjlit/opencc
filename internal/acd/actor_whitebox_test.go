package acd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

// TestStaleOfferResultIsIgnored drives the actor state directly: a result
// from offer attempt 1 arrives after the waiter was requeued and re-offered
// (attempt 2, different agent). The stale result must not touch the new
// offer's agent, connect ID or phase.
func TestStaleOfferResultIsIgnored(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := tpruntime.NewManager(context.Background(), logger)
	defer mgr.Close()
	devices := mgr.Devices()
	for _, ext := range []string{"1001", "1002"} {
		if _, err := devices.AgentLogin("test.local", userIDFor(ext), ext); err != nil {
			t.Fatal(err)
		}
	}
	m := &manager{logger: logger, devices: devices}
	s := newActorState(m)
	def := &QueueDefinition{
		Domain: "test.local", Name: "support", Enabled: true,
		MaxWait: 5 * time.Second, RingTimeout: time.Second, RetryDelay: 50 * time.Millisecond,
		Members: enabledMembers("1001", "1002"),
	}
	if err := NormalizeQueueDefinition(def); err != nil {
		t.Fatal(err)
	}
	s.applyQueue(def)
	qs := s.queues[queueKey{Domain: "test.local", Name: "support"}]

	key := tptypes.CallKey{Node: "fs1", ID: "call-stale-offer"}
	info, err := devices.TryAcquireForACD("test.local", userIDFor("1002"), tpregistry.AcquireRequest{
		QueueName: "support", CallKey: key, RetryDelay: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &waiter{
		id: 1, attemptID: "attempt-1", phase: phaseOffering,
		req: Request{
			CallKey: key, CallerLegID: "caller-leg",
			Domain: "test.local", QueueName: "support",
		},
		agent:      agentKey{Domain: "test.local", UserID: userIDFor("1002"), DeviceNumber: info.CurrentDeviceNumber},
		connectID:  "conn-2",
		offerSeq:   2,
		enqueuedAt: time.Now(), deadline: time.Now().Add(time.Minute),
		stats: &qs.stats,
	}
	s.waiters[w.id] = w
	qs.live[w.id] = w
	s.byCall[key] = map[uint64]*waiter{w.id: w}
	s.domainWait["test.local"]++

	staleResult := tpcontrol.ConnectResult{
		ConnectID: "conn-1", CallID: key.ID, Domain: "test.local",
		DeviceNumber: "1001", UserID: userIDFor("1001"), Node: "fs1", TargetLegID: "leg-old",
	}
	s.offerSubmitted(w.id, 1, staleResult, nil)
	s.offerDone(w.id, 1, staleResult, tpcontrol.ErrConnectTargetNoAnswer)

	if w.phase != phaseOffering {
		t.Fatalf("phase = %v, want offering (stale result requeued the waiter)", w.phase)
	}
	if w.agent.UserID != userIDFor("1002") || w.connectID != "conn-2" {
		t.Fatalf("stale result overwrote new offer: agent=%+v connectID=%q", w.agent, w.connectID)
	}
	info2, ok := devices.AgentInfo("test.local", userIDFor("1002"))
	if !ok || info2.Assignment == nil {
		t.Fatalf("agent 1002 assignment lost to stale result: %+v ok=%v", info2, ok)
	}
}

// TestFinishCompletesWhenMediaStopResultLost: with a media pool that never
// executes commands, finish() must still complete via mediaFinishTimeout.
func TestFinishCompletesWhenMediaStopResultLost(t *testing.T) {
	old := mediaFinishTimeout
	mediaFinishTimeout = 100 * time.Millisecond
	defer func() { mediaFinishTimeout = old }()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &manager{logger: logger, box: newMailbox()}
	pool := &mediaPool{m: m, workers: make([]mediaWorker, 1), stopCh: make(chan struct{})}
	pool.workers[0].signal = make(chan struct{}, 1)
	m.mediaPool = pool

	s := newActorState(m)
	qs := s.queue(queueKey{Domain: "test.local", Name: "support"})
	done := make(chan error, 1)
	now := time.Now()
	w := &waiter{
		id: 7, attemptID: "attempt-7", phase: phaseQueued,
		req: Request{
			CallKey:     tptypes.CallKey{Node: "fs1", ID: "call-lost-stop"},
			CallerLegID: "caller-leg", Domain: "test.local", QueueName: "support",
			OnDone: func(err error) { done <- err },
		},
		enqueuedAt: now, deadline: now.Add(time.Minute),
		moh:   "local_stream://default",
		stats: &qs.stats,
	}
	s.attach(w, qs)
	pool.startMOH(w, 0) // mediaUsed=true; command queued but never executed

	s.finish(w, QueueAttemptCanceled, ErrQueueCanceled, faultPlatform)

	deadline := time.Now().Add(2 * time.Second)
	for {
		if msg, ok := m.box.pop(); ok {
			s.handle(msg)
			continue
		}
		select {
		case err := <-done:
			if !errors.Is(err, ErrQueueCanceled) {
				t.Fatalf("OnDone err = %v, want ErrQueueCanceled", err)
			}
			if w.phase != phaseDone {
				t.Fatalf("phase = %v, want done", w.phase)
			}
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("finish never completed after media stop result was lost")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type stubQueueMedia struct{}

func (stubQueueMedia) Start(context.Context, tptypes.CallKey, string, string) error { return nil }
func (stubQueueMedia) Stop(context.Context, tptypes.CallKey, string) error          { return nil }
func (stubQueueMedia) Announce(context.Context, tptypes.CallKey, string, string, string, string) error {
	return nil
}

// TestMediaPoolSubmitRacingCloseSignalsEveryCommand races submissions against
// pool close: a command that passed the closed check just before close must
// still be answered (executed or errMediaStopped), never stranded in a
// drained worker queue with its done channel never signaled.
func TestMediaPoolSubmitRacingCloseSignalsEveryCommand(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for iter := range 300 {
		m := &manager{ctx: context.Background(), logger: logger, media: stubQueueMedia{}, box: newMailbox()}
		pool := newMediaPool(m, 4)
		var donesMu sync.Mutex
		var dones []chan error
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				local := make([]chan error, 0, 250)
				for range 250 {
					done := make(chan error, 1)
					local = append(local, done)
					pool.submit(mediaCommand{kind: mediaStart,
						key:  tptypes.CallKey{Node: "fs1", ID: "call-x"},
						leg:  "leg-1",
						done: done})
				}
				donesMu.Lock()
				dones = append(dones, local...)
				donesMu.Unlock()
			}()
		}
		time.Sleep(time.Duration(iter%7) * 20 * time.Microsecond)
		pool.close()
		wg.Wait()
		for _, done := range dones {
			if len(done) == 0 {
				t.Fatalf("iter %d: media command stranded by racing close (done never signaled)", iter)
			}
		}
		for i := range pool.workers {
			if queued := len(pool.workers[i].queue); queued != 0 {
				t.Fatalf("iter %d: %d media commands left stranded in worker queue after close", iter, queued)
			}
		}
	}
}
