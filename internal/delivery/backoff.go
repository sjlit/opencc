package delivery

import "time"

// Backoff gates retry attempts for a flush loop: retries wait for the current
// backoff interval, double on failure up to max, and reset after a success.
type Backoff struct {
	initial time.Duration
	max     time.Duration
	current time.Duration
	last    time.Time
}

func NewBackoff(initial, max time.Duration) *Backoff {
	if initial <= 0 {
		initial = time.Second
	}
	if max < initial {
		max = initial
	}
	return &Backoff{initial: initial, max: max, current: initial}
}

// Allowed reports whether a flush attempt may run now. Forced attempts
// (shutdown and post-outage drain) bypass the wait.
func (b *Backoff) Allowed(force bool, now time.Time) bool {
	if b == nil || force || b.last.IsZero() {
		return true
	}
	return now.Sub(b.last) >= b.current
}

// Attempt records that a flush attempt is starting at now.
func (b *Backoff) Attempt(now time.Time) {
	if b == nil {
		return
	}
	b.last = now
}

// Failure doubles the wait interval (capped at max) and returns the new wait.
func (b *Backoff) Failure() time.Duration {
	if b == nil {
		return 0
	}
	b.current *= 2
	if b.current > b.max {
		b.current = b.max
	}
	return b.current
}

// Success resets the wait interval to its initial value.
func (b *Backoff) Success() {
	if b == nil {
		return
	}
	b.current = b.initial
}

// Current returns the active backoff interval.
func (b *Backoff) Current() time.Duration {
	if b == nil {
		return 0
	}
	return b.current
}
