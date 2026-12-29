package acd

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

// scheduleAnnounce arms the next announcement timer for a waiting caller.
// Announcements also run while an offer is ringing (mirroring the previous
// implementation); they stop for good once prepareBridge marks the waiter
// answered. All of this runs on the actor; the timer only posts a message.
func (s *actorState) scheduleAnnounce(w *waiter) {
	if s.m.media == nil || w == nil || w.announceInterval <= 0 || w.announceTemplate == "" {
		return
	}
	if s.waiters[w.id] != w || w.announcePlaying {
		return
	}
	w.mediaMu.Lock()
	answered := w.answered
	w.mediaMu.Unlock()
	if answered {
		return
	}
	id := w.id
	interval := w.announceInterval
	w.announceTimer = time.AfterFunc(interval, func() {
		s.m.post(message{kind: msgAnnounce, id: id})
	})
}

func (s *actorState) onAnnounce(msg message) {
	switch msg.kind {
	case msgAnnounce:
		s.announce(msg.id)
	case msgAnnounceDone:
		s.announceDone(msg.id)
	case msgAnnounceStopped:
		s.announceStopped(msg.key, msg.leg)
	}
}

// announce starts one TTS announcement: stop MOH, then speak. Both commands
// go to the same per-call media worker, so they execute in order.
func (s *actorState) announce(id uint64) {
	w := s.waiters[id]
	if w == nil || w.announceInterval <= 0 {
		return
	}
	w.mediaMu.Lock()
	answered := w.answered
	w.mediaMu.Unlock()
	if answered {
		return
	}
	w.announceTimer = nil
	if w.announcePlaying {
		// The previous TTS is still playing; try again next interval.
		interval := w.announceInterval
		w.announceTimer = time.AfterFunc(interval, func() {
			s.m.post(message{kind: msgAnnounce, id: id})
		})
		return
	}
	position := s.positionLocked(w)
	waitSeconds := max(int(time.Since(w.enqueuedAt)/time.Second), 0)
	text := renderAnnouncement(w.announceTemplate, position, waitSeconds, w.req.QueueName)
	engine, voice := w.ttsEngine, w.ttsVoice
	w.announcePlaying = true
	// Recheck answered and submit both commands while holding mediaMu:
	// prepareBridge (stopNow) sets answered under the same lock, so either
	// the TTS commands are queued before its stop (and get interrupted by it
	// before bridging) or this announcement is abandoned entirely. Without
	// this, a speak command could be queued after the bridge-time stop and
	// leak a fragment of TTS into the bridged call.
	w.mediaMu.Lock()
	if w.answered {
		w.mediaMu.Unlock()
		w.announcePlaying = false
		return
	}
	w.mohActive = false
	w.mediaUsed = true
	s.m.mediaPool.submit(mediaCommand{kind: mediaStop, key: w.req.CallKey, leg: w.req.CallerLegID})
	s.m.mediaPool.submit(mediaCommand{kind: mediaAnnounce, key: w.req.CallKey, leg: w.req.CallerLegID,
		engine: engine, voice: voice, text: text, waiterID: w.id})
	w.mediaMu.Unlock()
	w.announceFallback = time.AfterFunc(estimateAnnounceDuration(text), func() {
		s.m.post(message{kind: msgAnnounceDone, id: id})
	})
}

// announceFailed handles a failed TTS submission (msgMediaResult with err):
// abandon this announcement cycle, restart MOH and reschedule.
func (s *actorState) announceFailed(id uint64) {
	w := s.waiters[id]
	if w == nil || !w.announcePlaying {
		return
	}
	w.mediaMu.Lock()
	answered := w.answered
	w.mediaMu.Unlock()
	if answered {
		return
	}
	w.announcePlaying = false
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
	s.m.mediaPool.startMOH(w, 0)
	s.scheduleAnnounce(w)
	s.m.logger.Warn("queue tts announcement failed",
		"call_id", w.req.CallKey.ID, "queue_name", w.req.QueueName, "leg_id", w.req.CallerLegID)
}

// announceDone ends an announcement cycle (playback finished or the fallback
// timer fired): restart MOH and schedule the next announcement, unless the
// agent has answered in the meantime.
func (s *actorState) announceDone(id uint64) {
	w := s.waiters[id]
	if w == nil || !w.announcePlaying {
		return
	}
	w.announcePlaying = false
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
	w.mediaMu.Lock()
	answered := w.answered
	w.mediaMu.Unlock()
	if answered {
		return
	}
	s.m.mediaPool.startMOH(w, 0)
	s.scheduleAnnounce(w)
}

func (s *actorState) announceStopped(key tptypes.CallKey, leg string) {
	var matched []*waiter
	for _, w := range s.byCall[key] {
		if w.req.CallerLegID == leg && w.announcePlaying {
			matched = append(matched, w)
		}
	}
	for _, w := range matched {
		s.announceDone(w.id)
	}
}

func (s *actorState) positionLocked(w *waiter) int {
	if w == nil {
		return 1
	}
	qs := s.queues[queueKey{Domain: w.req.Domain, Name: w.req.QueueName}]
	if qs == nil {
		return 1
	}
	position := 0
	for e := qs.waiters.Front(); e != nil; e = e.Next() {
		item, _ := e.Value.(*waiter)
		if item == nil {
			continue
		}
		position++
		if item == w {
			return position
		}
	}
	return 1
}

func renderAnnouncement(template string, position, waitSeconds int, queue string) string {
	return strings.NewReplacer(
		"{position}", strconv.Itoa(position),
		"{wait_seconds}", strconv.Itoa(waitSeconds),
		"{queue}", queue,
	).Replace(template)
}

func estimateAnnounceDuration(text string) time.Duration {
	runes := utf8.RuneCountInString(text)
	d := max(3*time.Second+time.Duration(runes)*350*time.Millisecond, 4*time.Second)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}
