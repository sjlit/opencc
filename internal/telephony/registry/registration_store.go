package registry

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// RegistrationSource identifies which system owns a registration record.
// FreeSWITCH-local registrations belong to one node; edge registrations come
// from a SIP edge (for example Kamailio) that sits in front of all nodes.
type RegistrationSource string

const (
	RegistrationSourceFS   RegistrationSource = "fs"
	RegistrationSourceEdge RegistrationSource = "edge"
)

var (
	ErrRegistrationStoreUnavailable = errors.New("registration store is unavailable")
	ErrRegistrationSourceNotAllowed = errors.New("registration source is not authoritative")
)

// RegistrationEventIdentity carries SIP identity used to reject stale edge
// registration events that arrive out of order or are retried.
type RegistrationEventIdentity struct {
	ContactID string
	SIPCallID string
	CSeq      int
}

// RegistrationApplyOptions controls how a registration write is merged with
// the current record.
type RegistrationApplyOptions struct {
	// SyncQueryStarted marks a snapshot reconciliation write. A live event or
	// unregister that happened after this instant must not be overwritten.
	SyncQueryStarted time.Time
}

// RegistrationClearOptions controls which registration a clear may remove.
type RegistrationClearOptions struct {
	// Source and Scope narrow the clear to one authority. Empty values match
	// any record. Edge unregisters without a scope clear every scope of the
	// same source.
	Source   RegistrationSource
	Scope    string
	Identity RegistrationEventIdentity
	At       time.Time
}

// RegistrationStore is the storage boundary for SIP registration state.
// MemoryRegistrationStore keeps the historical single-process behavior while
// RedisRegistrationStore shares the same semantics across instances.
type RegistrationStore interface {
	Apply(ctx context.Context, key DeviceKey, reg Registration, opts RegistrationApplyOptions) (bool, error)
	Clear(ctx context.Context, key DeviceKey, opts RegistrationClearOptions) (bool, error)
	Get(ctx context.Context, key DeviceKey, now time.Time) (Registration, bool, error)
	// Peek reads an active registration without deleting expired entries.
	Peek(ctx context.Context, key DeviceKey, now time.Time) (Registration, bool, error)
	ReconcileScope(ctx context.Context, source RegistrationSource, scope string, seen map[DeviceKey]struct{}, startedAt time.Time) (int, error)
	ClearScope(ctx context.Context, source RegistrationSource, scope string, now time.Time) (int, error)
	ClearAll(ctx context.Context, now time.Time) (int, error)
	SweepExpired(ctx context.Context, now time.Time) (int, error)
}

// registrationRecord is the persisted form used by both stores. LastSeen and
// ClearedAt are internal reconciliation watermarks; they are never exposed
// through the API.
type registrationRecord struct {
	Registration Registration `json:"registration"`
	LastSeen     time.Time    `json:"last_seen,omitempty"`
	ClearedAt    time.Time    `json:"cleared_at,omitempty"`
}

func (r registrationRecord) active() bool {
	return r.ClearedAt.IsZero() && r.Registration.Registered
}

func normalizeRegistrationRecord(reg Registration) Registration {
	if reg.Source == "" {
		reg.Source = RegistrationSourceFS
	}
	switch reg.Source {
	case RegistrationSourceFS:
		if reg.Node == "" {
			reg.Node = reg.Scope
		}
		if reg.Node == "" {
			reg.Node = strings.TrimSpace(reg.Registrar)
		}
		if reg.Scope == "" {
			reg.Scope = reg.Node
		}
	case RegistrationSourceEdge:
		// Edge registrations are not pinned to a FreeSWITCH node: the edge
		// routes to the contact regardless of which node originates the call.
		reg.Node = ""
		if reg.Scope == "" {
			reg.Scope = strings.TrimSpace(reg.Registrar)
		}
		if reg.Scope == "" {
			reg.Scope = string(RegistrationSourceEdge)
		}
	}
	reg.Registered = true
	return reg
}

func registrationNode(reg Registration) string {
	if reg.Node != "" {
		return reg.Node
	}
	if reg.Scope != "" {
		return reg.Scope
	}
	return strings.TrimSpace(reg.Registrar)
}

func registrationExpired(reg Registration, now time.Time) bool {
	return reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt)
}

func isStaleRegistrationUpdate(existing, incoming Registration) bool {
	if existing.Source != incoming.Source {
		return false
	}
	if existing.SIPCallID != "" && incoming.SIPCallID != "" &&
		existing.SIPCallID == incoming.SIPCallID &&
		existing.CSeq > 0 && incoming.CSeq > 0 &&
		incoming.CSeq < existing.CSeq {
		return true
	}
	if existing.RegisteredAt != nil && incoming.RegisteredAt != nil &&
		incoming.RegisteredAt.Before(*existing.RegisteredAt) {
		return true
	}
	return false
}

// applyRegistrationRecord merges one live or sync registration into a record.
// It returns false when the write must be ignored.
func applyRegistrationRecord(rec *registrationRecord, reg Registration, opts RegistrationApplyOptions, now time.Time) bool {
	reg = normalizeRegistrationRecord(reg)
	if !opts.SyncQueryStarted.IsZero() {
		if !rec.ClearedAt.IsZero() && rec.ClearedAt.After(opts.SyncQueryStarted) {
			return false
		}
		if rec.active() && rec.LastSeen.After(opts.SyncQueryStarted) {
			return false
		}
	}
	if rec.active() && isStaleRegistrationUpdate(rec.Registration, reg) {
		return false
	}
	if reg.RegisteredAt == nil {
		at := now
		reg.RegisteredAt = &at
	}
	rec.Registration = reg
	rec.LastSeen = now
	rec.ClearedAt = time.Time{}
	return true
}

func staleClearIdentity(existing Registration, identity RegistrationEventIdentity) bool {
	if identity.SIPCallID != "" && existing.SIPCallID != "" && identity.SIPCallID != existing.SIPCallID {
		return true
	}
	if identity.ContactID != "" && existing.ContactID != "" && identity.ContactID != existing.ContactID {
		return true
	}
	if identity.SIPCallID != "" && existing.SIPCallID != "" &&
		identity.SIPCallID == existing.SIPCallID &&
		identity.CSeq > 0 && existing.CSeq > 0 &&
		identity.CSeq < existing.CSeq {
		return true
	}
	return false
}

// clearRegistrationRecord applies a clear/tombstone to one record.
func clearRegistrationRecord(rec *registrationRecord, opts RegistrationClearOptions, now time.Time) bool {
	if opts.At.IsZero() {
		opts.At = now
	}
	if rec.active() {
		if opts.Source != "" && rec.Registration.Source != opts.Source {
			return false
		}
		if opts.Scope != "" && rec.Registration.Scope != opts.Scope {
			return false
		}
		if staleClearIdentity(rec.Registration, opts.Identity) {
			return false
		}
	}
	*rec = registrationRecord{ClearedAt: opts.At}
	return true
}

func registrationKeyValid(key DeviceKey) bool {
	return domainPattern.MatchString(key.Domain) && deviceNumberPattern.MatchString(key.Number)
}

// MemoryRegistrationStore is the default in-process registration store.
type MemoryRegistrationStore struct {
	mu      sync.Mutex
	records map[DeviceKey]registrationRecord
}

func NewMemoryRegistrationStore() *MemoryRegistrationStore {
	return &MemoryRegistrationStore{records: make(map[DeviceKey]registrationRecord)}
}

func (s *MemoryRegistrationStore) pruneLocked(now time.Time) {
	for key, rec := range s.records {
		if rec.active() {
			continue
		}
		if !rec.ClearedAt.IsZero() && now.Sub(rec.ClearedAt) > registrationTombstoneTTL {
			delete(s.records, key)
		}
	}
}

func (s *MemoryRegistrationStore) Apply(ctx context.Context, key DeviceKey, reg Registration, opts RegistrationApplyOptions) (bool, error) {
	if err := ctxErr(ctx); err != nil {
		return false, err
	}
	if !registrationKeyValid(key) {
		return false, ErrInvalidArgument
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	rec := s.records[key]
	if !applyRegistrationRecord(&rec, reg, opts, now) {
		return false, nil
	}
	s.records[key] = rec
	return true, nil
}

func (s *MemoryRegistrationStore) Clear(ctx context.Context, key DeviceKey, opts RegistrationClearOptions) (bool, error) {
	if err := ctxErr(ctx); err != nil {
		return false, err
	}
	if !registrationKeyValid(key) {
		return false, ErrInvalidArgument
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	rec := s.records[key]
	if !clearRegistrationRecord(&rec, opts, now) {
		return false, nil
	}
	s.records[key] = rec
	return true, nil
}

func (s *MemoryRegistrationStore) Get(ctx context.Context, key DeviceKey, now time.Time) (Registration, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return Registration{}, false, err
	}
	if !registrationKeyValid(key) {
		return Registration{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[key]
	if !ok || !rec.active() {
		return Registration{}, false, nil
	}
	if registrationExpired(rec.Registration, now) {
		delete(s.records, key)
		return Registration{}, false, nil
	}
	return rec.Registration, true, nil
}

func (s *MemoryRegistrationStore) Peek(ctx context.Context, key DeviceKey, now time.Time) (Registration, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return Registration{}, false, err
	}
	if !registrationKeyValid(key) {
		return Registration{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[key]
	if !ok || !rec.active() || registrationExpired(rec.Registration, now) {
		return Registration{}, false, nil
	}
	return rec.Registration, true, nil
}

func (s *MemoryRegistrationStore) ReconcileScope(ctx context.Context, source RegistrationSource, scope string, seen map[DeviceKey]struct{}, startedAt time.Time) (int, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, rec := range s.records {
		if !rec.active() || rec.Registration.Source != source || rec.Registration.Scope != scope {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		if rec.LastSeen.After(startedAt) {
			continue
		}
		delete(s.records, key)
		removed++
	}
	return removed, nil
}

func (s *MemoryRegistrationStore) ClearScope(ctx context.Context, source RegistrationSource, scope string, now time.Time) (int, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	for key, rec := range s.records {
		if !rec.active() {
			continue
		}
		if rec.Registration.Source != source || rec.Registration.Scope != scope {
			continue
		}
		s.records[key] = registrationRecord{ClearedAt: now}
		removed++
	}
	return removed, nil
}

func (s *MemoryRegistrationStore) ClearAll(ctx context.Context, now time.Time) (int, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	for key, rec := range s.records {
		if !rec.active() {
			continue
		}
		s.records[key] = registrationRecord{ClearedAt: now}
		removed++
	}
	return removed, nil
}

func (s *MemoryRegistrationStore) SweepExpired(ctx context.Context, now time.Time) (int, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, rec := range s.records {
		if !rec.active() {
			continue
		}
		if registrationExpired(rec.Registration, now) {
			delete(s.records, key)
			removed++
		}
	}
	return removed, nil
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
