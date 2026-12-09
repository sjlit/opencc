package httpapi

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a small in-process token bucket keyed by an arbitrary string.
// It is used to throttle credential endpoints; no external dependency is
// needed for a single-process deployment.
type rateLimiter struct {
	mutex       sync.Mutex
	buckets     map[string]*rateBucket
	now         func() time.Time
	lastCleanup time.Time
}

type rateBucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{
		buckets: make(map[string]*rateBucket),
		now:     time.Now,
	}
}

// allow consumes one token from key. A non-positive perMinute disables the
// dimension. When denied it returns a suggested Retry-After duration.
func (l *rateLimiter) allow(key string, perMinute, burst int) (bool, time.Duration) {
	if l == nil || perMinute <= 0 {
		return true, 0
	}
	if burst <= 0 {
		burst = 1
	}
	now := l.now()
	rate := float64(perMinute) / 60.0

	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.cleanupLocked(now)

	bucket := l.buckets[key]
	if bucket == nil {
		bucket = &rateBucket{tokens: float64(burst), last: now}
		l.buckets[key] = bucket
	}
	if elapsed := now.Sub(bucket.last).Seconds(); elapsed > 0 {
		bucket.tokens = math.Min(float64(burst), bucket.tokens+elapsed*rate)
		bucket.last = now
	}
	if bucket.tokens < 1 {
		waitSeconds := (1 - bucket.tokens) / rate
		if waitSeconds < 1 {
			waitSeconds = 1
		}
		return false, time.Duration(waitSeconds * float64(time.Second))
	}
	bucket.tokens--
	return true, 0
}

func (l *rateLimiter) reset(key string) {
	if l == nil {
		return
	}
	l.mutex.Lock()
	delete(l.buckets, key)
	l.mutex.Unlock()
}

func (l *rateLimiter) cleanupLocked(now time.Time) {
	if now.Sub(l.lastCleanup) < time.Minute {
		return
	}
	l.lastCleanup = now
	for key, bucket := range l.buckets {
		if now.Sub(bucket.last) > 10*time.Minute {
			delete(l.buckets, key)
		}
	}
}

// clientIP returns the peer address used for rate limiting. X-Forwarded-For
// is intentionally ignored: trusting it without an explicit trusted-proxy
// configuration would let clients bypass the limiter.
func clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func writeRateLimited(w http.ResponseWriter, r *http.Request, retryAfter time.Duration) {
	seconds := int(math.Ceil(retryAfter.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, "RATE_LIMITED",
		"too many requests; retry later", requestID(r.Context()))
}
