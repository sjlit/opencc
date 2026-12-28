package auth

import (
	"crypto/sha256"
	"sync"
	"sync/atomic"
	"time"
)

const (
	principalCacheShards   = 64
	principalCachePerShard = 256
	// principalCacheTTL bounds staleness if an out-of-band database change
	// bypasses the service's explicit invalidation. Normal API mutations
	// invalidate immediately and do not wait for this TTL.
	principalCacheTTL = time.Minute
)

// principalCache stores authenticated principals for active sessions. It is
// strictly an in-process read cache: every mutation path in the service must
// invalidate affected entries so logout, disable, password changes and role
// permission changes remain immediately effective.
type principalCache struct {
	shards [principalCacheShards]principalCacheShard
	// generation is advanced by every invalidation. A cache miss captures the
	// generation before reading the database and only populates the cache if
	// it is unchanged, so a slow loader cannot reinsert stale authorization
	// data after an invalidation.
	generation atomic.Uint64
}

type principalCacheShard struct {
	mu      sync.RWMutex
	entries map[string]*cachedPrincipal
}

type cachedPrincipal struct {
	principal Principal
	expiresAt time.Time
}

func newPrincipalCache() *principalCache {
	c := &principalCache{}
	for i := range c.shards {
		c.shards[i].entries = make(map[string]*cachedPrincipal)
	}
	return c
}

func (c *principalCache) shardFor(sessionID string) *principalCacheShard {
	// FNV-1a keeps lookups allocation-free on the hot path.
	var hash uint32 = 2166136261
	for i := 0; i < len(sessionID); i++ {
		hash ^= uint32(sessionID[i])
		hash *= 16777619
	}
	return &c.shards[hash&(principalCacheShards-1)]
}

func (c *principalCache) get(sessionID string, now time.Time) (Principal, bool) {
	if c == nil || sessionID == "" {
		return Principal{}, false
	}
	shard := c.shardFor(sessionID)
	shard.mu.RLock()
	entry, ok := shard.entries[sessionID]
	shard.mu.RUnlock()
	if !ok {
		return Principal{}, false
	}
	if !entry.expiresAt.After(now) {
		shard.mu.Lock()
		if current, exists := shard.entries[sessionID]; exists && current == entry {
			delete(shard.entries, sessionID)
		}
		shard.mu.Unlock()
		return Principal{}, false
	}
	return entry.principal, true
}

func (c *principalCache) loadGeneration() uint64 {
	if c == nil {
		return 0
	}
	return c.generation.Load()
}

func (c *principalCache) put(sessionID string, principal Principal, expiresAt time.Time, generation uint64) {
	if c == nil || sessionID == "" {
		return
	}
	shard := c.shardFor(sessionID)
	shard.mu.Lock()
	if c.generation.Load() != generation {
		shard.mu.Unlock()
		return
	}
	if _, exists := shard.entries[sessionID]; !exists && len(shard.entries) >= principalCachePerShard {
		now := time.Now()
		for id, entry := range shard.entries {
			if !entry.expiresAt.After(now) {
				delete(shard.entries, id)
			}
		}
		if len(shard.entries) >= principalCachePerShard {
			for id := range shard.entries {
				delete(shard.entries, id)
				break
			}
		}
	}
	shard.entries[sessionID] = &cachedPrincipal{
		principal: principal,
		expiresAt: expiresAt,
	}
	shard.mu.Unlock()
}

func (c *principalCache) invalidateSession(sessionID string) {
	if c == nil || sessionID == "" {
		return
	}
	c.generation.Add(1)
	shard := c.shardFor(sessionID)
	shard.mu.Lock()
	delete(shard.entries, sessionID)
	shard.mu.Unlock()
}

func (c *principalCache) invalidateUser(userID uint64, exceptSessionID string) {
	if c == nil {
		return
	}
	c.generation.Add(1)
	for i := range c.shards {
		shard := &c.shards[i]
		shard.mu.Lock()
		for id, entry := range shard.entries {
			if entry.principal.UserID == userID && id != exceptSessionID {
				delete(shard.entries, id)
			}
		}
		shard.mu.Unlock()
	}
}

func (c *principalCache) invalidateRole(roleID uint64) {
	if c == nil {
		return
	}
	c.generation.Add(1)
	for i := range c.shards {
		shard := &c.shards[i]
		shard.mu.Lock()
		for id, entry := range shard.entries {
			if entry.principal.RoleID == roleID {
				delete(shard.entries, id)
			}
		}
		shard.mu.Unlock()
	}
}

func (c *principalCache) invalidateAll() {
	if c == nil {
		return
	}
	c.generation.Add(1)
	for i := range c.shards {
		shard := &c.shards[i]
		shard.mu.Lock()
		shard.entries = make(map[string]*cachedPrincipal)
		shard.mu.Unlock()
	}
}

// claimsCache avoids re-verifying the HMAC and re-parsing JWT JSON on every
// request. It only holds already-validated claims; session revocation is still
// enforced by principalCache, so revoking a session never depends on clearing
// this cache.
type claimsCache struct {
	shards [principalCacheShards]claimsCacheShard
}

type claimsCacheShard struct {
	mu      sync.RWMutex
	entries map[[sha256.Size]byte]*cachedClaims
}

type cachedClaims struct {
	claims    *Claims
	expiresAt time.Time
}

func newClaimsCache() *claimsCache {
	c := &claimsCache{}
	for i := range c.shards {
		c.shards[i].entries = make(map[[sha256.Size]byte]*cachedClaims)
	}
	return c
}

func (c *claimsCache) shardFor(tokenHash [sha256.Size]byte) *claimsCacheShard {
	return &c.shards[tokenHash[0]&(principalCacheShards-1)]
}

func (c *claimsCache) get(rawToken string, now time.Time) (*Claims, bool) {
	if c == nil || rawToken == "" {
		return nil, false
	}
	key := sha256.Sum256([]byte(rawToken))
	shard := c.shardFor(key)
	shard.mu.RLock()
	entry, ok := shard.entries[key]
	shard.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if !entry.expiresAt.After(now) {
		shard.mu.Lock()
		if current, exists := shard.entries[key]; exists && current == entry {
			delete(shard.entries, key)
		}
		shard.mu.Unlock()
		return nil, false
	}
	return entry.claims, true
}

func (c *claimsCache) put(rawToken string, claims *Claims, expiresAt time.Time) {
	if c == nil || rawToken == "" || claims == nil {
		return
	}
	key := sha256.Sum256([]byte(rawToken))
	shard := c.shardFor(key)
	shard.mu.Lock()
	if _, exists := shard.entries[key]; !exists && len(shard.entries) >= principalCachePerShard {
		now := time.Now()
		for id, entry := range shard.entries {
			if !entry.expiresAt.After(now) {
				delete(shard.entries, id)
			}
		}
		if len(shard.entries) >= principalCachePerShard {
			for id := range shard.entries {
				delete(shard.entries, id)
				break
			}
		}
	}
	shard.entries[key] = &cachedClaims{claims: claims, expiresAt: expiresAt}
	shard.mu.Unlock()
}
