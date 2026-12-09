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

// clientIP returns the peer address used for rate limiting and metrics access.
// X-Forwarded-For is only honored when the direct peer is listed in
// http.trusted_proxies; otherwise a client could spoof the header and bypass
// per-IP limits.
func (s *Server) clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	peer := remoteHost(r.RemoteAddr)
	if peer == "" {
		return ""
	}
	if s == nil || len(s.trustedProxies) == 0 || !ipInNetworks(peer, s.trustedProxies) {
		return peer
	}

	const maxForwardedEntries = 32
	entries := make([]string, 0, 4)
	for _, header := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if len(entries) >= maxForwardedEntries {
				return peer
			}
			entries = append(entries, part)
		}
	}
	// Walk from the closest hop to the client. The first address that is not
	// a trusted proxy is the real client.
	for i := len(entries) - 1; i >= 0; i-- {
		ip := normalizeForwardedIP(entries[i])
		if ip == "" {
			// A malformed chain is treated as untrusted instead of guessing.
			return peer
		}
		if !ipInNetworks(ip, s.trustedProxies) {
			return ip
		}
	}
	return peer
}

func remoteHost(addr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(addr)
}

func normalizeForwardedIP(raw string) string {
	raw = strings.Trim(strings.TrimSpace(raw), `"`)
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.TrimPrefix(strings.TrimSuffix(raw, "]"), "[")
	ip := net.ParseIP(raw)
	if ip == nil {
		return ""
	}
	return ip.String()
}

func parseTrustedProxies(values []string) []*net.IPNet {
	result := make([]*net.IPNet, 0, len(values))
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, network, err := net.ParseCIDR(raw); err == nil {
			result = append(result, network)
			continue
		}
		ip := net.ParseIP(raw)
		if ip == nil {
			continue
		}
		bits := 128
		if ip.To4() != nil {
			bits = 32
			ip = ip.To4()
		}
		result = append(result, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return result
}

func ipInNetworks(value string, networks []*net.IPNet) bool {
	ip := net.ParseIP(value)
	if ip == nil {
		return false
	}
	for _, network := range networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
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
