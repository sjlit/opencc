package push

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/identity"
)

const defaultTicketTTL = 30 * time.Second

type ticketEntry struct {
	principal identity.Principal
	expiresAt time.Time
}

// TicketStore issues short-lived single-use tickets for WebSocket upgrades.
// Browser WebSocket handshakes cannot carry an Authorization header, so the
// client first obtains a ticket over an authenticated REST call and presents
// it as a query parameter once.
type TicketStore struct {
	mu        sync.Mutex
	ttl       time.Duration
	now       func() time.Time
	tickets   map[string]ticketEntry
	lastSweep time.Time
}

func NewTicketStore(ttl time.Duration) *TicketStore {
	if ttl <= 0 {
		ttl = defaultTicketTTL
	}
	return &TicketStore{
		ttl:     ttl,
		now:     time.Now,
		tickets: make(map[string]ticketEntry),
	}
}

// Issue creates a new one-time ticket bound to the principal.
func (s *TicketStore) Issue(principal identity.Principal) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now()
	expires := now.Add(s.ttl)

	s.mu.Lock()
	s.sweepLocked(now)
	s.tickets[token] = ticketEntry{principal: principal, expiresAt: expires}
	s.mu.Unlock()
	return token, expires, nil
}

// Consume validates and removes a ticket. A ticket can be consumed at most
// once, even when it has already expired.
func (s *TicketStore) Consume(token string) (identity.Principal, bool) {
	if token == "" {
		return identity.Principal{}, false
	}
	now := s.now()
	s.mu.Lock()
	entry, ok := s.tickets[token]
	if ok {
		delete(s.tickets, token)
	}
	s.mu.Unlock()
	if !ok || !now.Before(entry.expiresAt) {
		return identity.Principal{}, false
	}
	return entry.principal, true
}

func (s *TicketStore) sweepLocked(now time.Time) {
	if now.Sub(s.lastSweep) < time.Minute {
		return
	}
	s.lastSweep = now
	for token, entry := range s.tickets {
		if !now.Before(entry.expiresAt) {
			delete(s.tickets, token)
		}
	}
}
