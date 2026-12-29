package acd

import (
	"context"
	"errors"
	"hash/fnv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

type mediaCommandKind int

const (
	mediaStart mediaCommandKind = iota + 1
	mediaStop
	mediaAnnounce
)

func (k mediaCommandKind) String() string {
	switch k {
	case mediaStart:
		return "start"
	case mediaStop:
		return "stop"
	case mediaAnnounce:
		return "announce"
	default:
		return "unknown"
	}
}

type mediaCommand struct {
	kind     mediaCommandKind
	key      tptypes.CallKey
	leg      string
	sound    string
	engine   string
	voice    string
	text     string
	waiterID uint64     // non-zero: result returns to the actor as msgMediaResult
	attempt  int        // MOH start attempt number
	done     chan error // non-nil: a synchronous waiter (prepareBridge) reads it
}

// mediaPool runs media commands on a fixed set of workers. Commands for one
// call are routed to the same worker (by CallKey hash), so per-call ordering
// (start -> stop -> announce -> stop) is preserved while different calls
// proceed in parallel.
type mediaPool struct {
	m       *manager
	workers []mediaWorker
	wg      sync.WaitGroup
	stopCh  chan struct{}
	closed  atomic.Bool

	closeOnce sync.Once
}

type mediaWorker struct {
	mu     sync.Mutex
	queue  []mediaCommand
	signal chan struct{}
}

func newMediaPool(m *manager, n int) *mediaPool {
	if n <= 0 {
		n = 1
	}
	p := &mediaPool{
		m:       m,
		workers: make([]mediaWorker, n),
		stopCh:  make(chan struct{}),
	}
	for i := range p.workers {
		p.workers[i].signal = make(chan struct{}, 1)
		p.wg.Add(1)
		go p.runWorker(&p.workers[i])
	}
	return p
}

func callSlot(key tptypes.CallKey, n int) int {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key.Node))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key.ID))
	return int(h.Sum64() % uint64(n))
}

// submit queues a command on the worker owning its call. After close, the
// command is answered with errMediaStopped (including an actor result for
// waiter-bound commands, so finish() never waits forever).
func (p *mediaPool) submit(cmd mediaCommand) {
	if p == nil {
		signalMediaDone(cmd, errMediaStopped)
		return
	}
	if p.closed.Load() {
		p.signalStopped(cmd)
		return
	}
	w := &p.workers[callSlot(cmd.key, len(p.workers))]
	w.mu.Lock()
	// Recheck under the worker lock: close() stores closed before draining
	// each worker queue under the same lock, so a submit that passed the
	// fast-path check before close still cannot slip a command into a queue
	// after it was drained.
	if p.closed.Load() {
		w.mu.Unlock()
		p.signalStopped(cmd)
		return
	}
	w.queue = append(w.queue, cmd)
	w.mu.Unlock()
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

func (p *mediaPool) signalStopped(cmd mediaCommand) {
	signalMediaDone(cmd, errMediaStopped)
	if cmd.waiterID != 0 {
		p.m.post(message{kind: msgMediaResult, id: cmd.waiterID,
			media: cmd.kind, err: errMediaStopped, attempt: cmd.attempt})
	}
}

func signalMediaDone(cmd mediaCommand, err error) {
	if cmd.done == nil {
		return
	}
	select {
	case cmd.done <- err:
	default:
	}
}

func (p *mediaPool) runWorker(w *mediaWorker) {
	defer p.wg.Done()
	for {
		select {
		case <-p.stopCh:
			return
		case <-w.signal:
			for {
				w.mu.Lock()
				if len(w.queue) == 0 {
					w.mu.Unlock()
					break
				}
				cmd := w.queue[0]
				w.queue[0] = mediaCommand{}
				w.queue = w.queue[1:]
				if len(w.queue) == 0 {
					w.queue = nil
				}
				w.mu.Unlock()
				p.execute(cmd)
			}
		}
	}
}

func (p *mediaPool) execute(cmd mediaCommand) {
	ctx, cancel := context.WithTimeout(p.m.ctx, mediaCommandTimeout)
	var err error
	switch cmd.kind {
	case mediaStart:
		err = p.m.media.Start(ctx, cmd.key, cmd.leg, cmd.sound)
	case mediaStop:
		err = p.m.media.Stop(ctx, cmd.key, cmd.leg)
	case mediaAnnounce:
		err = p.m.media.Announce(ctx, cmd.key, cmd.leg, cmd.engine, cmd.voice, cmd.text)
	}
	cancel()
	if esl.IsGoneChannel(err) {
		// The caller hung up before the command reached FreeSWITCH; this is
		// expected teardown, not a media failure.
		p.m.logger.Debug("queue media skipped for gone channel",
			"call_id", cmd.key.ID, "leg_id", cmd.leg, "kind", cmd.kind, "error", err)
		err = nil
	}
	if err != nil {
		p.m.logger.Warn("queue media command failed",
			"call_id", cmd.key.ID, "leg_id", cmd.leg, "kind", cmd.kind, "error", err)
		metrics.Counter("acd_media_failures_total", map[string]string{
			"kind": cmd.kind.String(),
		}).Add(1)
	}
	signalMediaDone(cmd, err)
	if cmd.waiterID != 0 {
		p.m.post(message{kind: msgMediaResult, id: cmd.waiterID,
			media: cmd.kind, err: err, attempt: cmd.attempt})
	}
}

// close answers every queued command with errMediaStopped and stops workers.
// Safe on a nil pool and on repeated calls.
func (p *mediaPool) close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		for i := range p.workers {
			w := &p.workers[i]
			w.mu.Lock()
			queued := w.queue
			w.queue = nil
			w.mu.Unlock()
			for _, cmd := range queued {
				p.signalStopped(cmd)
			}
		}
		close(p.stopCh)
	})
	p.wg.Wait()
}

// startMOH starts waiting music for a queued caller. Failures return via
// msgMediaResult and are retried with backoff by the actor (see onMedia).
func (p *mediaPool) startMOH(w *waiter, attempt int) {
	if p == nil || w.moh == "" {
		return
	}
	w.mediaMu.Lock()
	if w.answered || w.mohActive {
		w.mediaMu.Unlock()
		return
	}
	w.mohActive, w.mediaUsed = true, true
	w.mediaMu.Unlock()
	p.submit(mediaCommand{kind: mediaStart, key: w.req.CallKey, leg: w.req.CallerLegID,
		sound: w.moh, waiterID: w.id, attempt: attempt})
}

// stop asks to stop all media on the caller leg; the result returns to the
// actor as msgMediaResult(kind=mediaStop). It reports false when no media
// was ever started, letting finish() complete synchronously.
func (p *mediaPool) stop(w *waiter) bool {
	if p == nil {
		return false
	}
	w.mediaMu.Lock()
	used := w.mediaUsed
	w.mohActive, w.mediaUsed = false, false
	w.mediaMu.Unlock()
	if !used {
		return false
	}
	p.submit(mediaCommand{kind: mediaStop, key: w.req.CallKey, leg: w.req.CallerLegID, waiterID: w.id})
	return true
}

// stopNow stops media and waits for the result synchronously (prepareBridge).
// On failure mediaUsed stays true so the post-bridge finish retries the stop.
func (p *mediaPool) stopNow(ctx context.Context, w *waiter) error {
	if p == nil {
		return nil
	}
	w.mediaMu.Lock()
	used := w.mediaUsed
	w.mohActive = false
	w.answered = true
	w.mediaMu.Unlock()
	if !used {
		return nil
	}
	done := make(chan error, 1)
	p.submit(mediaCommand{kind: mediaStop, key: w.req.CallKey, leg: w.req.CallerLegID, done: done})
	select {
	case err := <-done:
		if err == nil {
			w.mediaMu.Lock()
			w.mediaUsed = false
			w.mediaMu.Unlock()
		}
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// prepareBridge stops queue media right before uuid_bridge. The agent has
// already answered, so a stop failure is logged and bridging proceeds; the
// answered finish path retries the stop afterwards.
func (m *manager) prepareBridge(ctx context.Context, w *waiter) error {
	if m == nil || w == nil {
		return nil
	}
	if err := m.mediaPool.stopNow(ctx, w); err != nil && !errors.Is(err, errMediaStopped) {
		m.logger.Warn("stop queue media before bridge failed; bridging anyway",
			"call_id", w.req.CallKey.ID, "leg_id", w.req.CallerLegID, "error", err)
	}
	return nil
}

// onMedia handles media results and MOH retries on the actor.
func (s *actorState) onMedia(msg message) {
	if msg.kind == msgMediaRetry {
		w := s.waiters[msg.id]
		if w == nil || w.phase != phaseQueued {
			return
		}
		w.mediaMu.Lock()
		playing, active := w.announcePlaying, w.mohActive
		w.mediaMu.Unlock()
		if playing || active {
			return
		}
		s.m.mediaPool.startMOH(w, msg.attempt)
		return
	}
	switch msg.media {
	case mediaStop:
		// finish() phase two: the stop result arrived, fire OnDone now.
		if w := s.finishing[msg.id]; w != nil {
			s.complete(w)
		}
	case mediaStart:
		w := s.waiters[msg.id]
		if w == nil || w.phase != phaseQueued {
			return
		}
		w.mediaMu.Lock()
		w.mohActive = msg.err == nil
		w.mediaMu.Unlock()
		if msg.err != nil && !errors.Is(msg.err, errMediaStopped) && msg.attempt < mohMaxRetries {
			id, attempt := w.id, msg.attempt+1
			time.AfterFunc(mohRetryBackoff<<msg.attempt, func() {
				s.m.post(message{kind: msgMediaRetry, id: id, attempt: attempt})
			})
		}
	case mediaAnnounce:
		if msg.err != nil {
			s.announceFailed(msg.id)
		}
	}
}
