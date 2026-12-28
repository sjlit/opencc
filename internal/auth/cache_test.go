package auth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/store"
)

type countingSessions struct {
	*fakeSessions
	validates atomic.Int64
}

func (c *countingSessions) ValidateSession(ctx context.Context, id string) (*store.AuthSession, *store.User, error) {
	c.validates.Add(1)
	return c.fakeSessions.ValidateSession(ctx, id)
}

type blockingSessions struct {
	*fakeSessions
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingSessions) ValidateSession(ctx context.Context, id string) (*store.AuthSession, *store.User, error) {
	session, user, err := b.fakeSessions.ValidateSession(ctx, id)
	b.once.Do(func() {
		close(b.entered)
		<-b.release
	})
	return session, user, err
}

type countingRoles struct {
	*fakeRoles
	lookups atomic.Int64
}

func (c *countingRoles) PermissionsForRole(ctx context.Context, roleID uint64) ([]string, error) {
	c.lookups.Add(1)
	return c.fakeRoles.PermissionsForRole(ctx, roleID)
}

func TestPrincipalCacheSkipsDatabaseOnHit(t *testing.T) {
	base, users, sessions, user := testService(t)
	roles := &countingRoles{fakeRoles: newFakeRoles()}
	roles.perms[1] = []string{"monitor.agent.view"}
	countingSessions := &countingSessions{fakeSessions: sessions}
	service := NewService(base.tokens, users, roles, countingSessions, time.Hour)
	ctx := context.Background()

	_, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	// Login resolves permissions for its response; only requests after login
	// should exercise the authenticated cache path.
	roleLookupsAfterLogin := roles.lookups.Load()
	for i := 0; i < 5; i++ {
		principal, err := service.Authenticate(ctx, pair.AccessToken)
		if err != nil {
			t.Fatal(err)
		}
		if principal.UserID != user.ID || !principal.HasPermission("monitor.agent.view") {
			t.Fatalf("unexpected principal: %+v", principal)
		}
	}
	if got := countingSessions.validates.Load(); got != 1 {
		t.Fatalf("session validations = %d, want 1", got)
	}
	if got := roles.lookups.Load() - roleLookupsAfterLogin; got != 1 {
		t.Fatalf("permission lookups during requests = %d, want 1", got)
	}
}

func TestPrincipalCacheInvalidationKeepsSecuritySemantics(t *testing.T) {
	service, users, _, _ := testService(t)
	ctx := context.Background()
	roles := service.roles.(*fakeRoles)

	_, first, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}

	principal, err := service.Authenticate(ctx, first.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if principal.HasPermission("monitor.listen") {
		t.Fatal("unexpected permission before role update")
	}

	roles.mu.Lock()
	roles.perms[principal.RoleID] = []string{"monitor.agent.view", "monitor.listen"}
	roles.mu.Unlock()
	stale, err := service.Authenticate(ctx, first.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if stale.HasPermission("monitor.listen") {
		t.Fatal("cached principal unexpectedly reflected role update before invalidation")
	}
	service.InvalidateRole(principal.RoleID)
	fresh, err := service.Authenticate(ctx, first.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.HasPermission("monitor.listen") {
		t.Fatal("role invalidation did not refresh permissions")
	}

	// Revoking all but the current session must leave the current cached
	// principal usable and immediately reject the other session.
	if _, err := service.Authenticate(ctx, second.AccessToken); err != nil {
		t.Fatal(err)
	}
	if err := service.RevokeUserSessions(ctx, principal.UserID, principal.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, second.AccessToken); err == nil {
		t.Fatal("revoked session still authenticated from cache")
	}
	if _, err := service.Authenticate(ctx, first.AccessToken); err != nil {
		t.Fatalf("current session was invalidated: %v", err)
	}

	// Logout must invalidate the cached principal even before the next
	// request would naturally validate the session.
	if err := service.Logout(ctx, principal.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, first.AccessToken); err == nil {
		t.Fatal("logged-out session still authenticated from cache")
	}

	// Disabling a user and invalidating the user cache must reject the
	// principal on the next request.
	_, third, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, third.AccessToken); err != nil {
		t.Fatal(err)
	}
	users.mu.Lock()
	stored := users.byID[principal.UserID]
	stored.Enabled = false
	users.byID[principal.UserID] = stored
	users.mu.Unlock()
	service.InvalidateUser(principal.UserID)
	if _, err := service.Authenticate(ctx, third.AccessToken); err == nil {
		t.Fatal("disabled user still authenticated from cache")
	}
}

func TestPrincipalCacheDoesNotReinsertStaleLoaderAfterInvalidation(t *testing.T) {
	base, users, sessions, user := testService(t)
	blocking := &blockingSessions{
		fakeSessions: sessions,
		entered:      make(chan struct{}),
		release:      make(chan struct{}),
	}
	service := NewService(base.tokens, base.users, base.roles, blocking, time.Hour)
	ctx := context.Background()
	_, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := service.Authenticate(ctx, pair.AccessToken)
		result <- err
	}()
	<-blocking.entered

	// The in-flight loader has already read the old enabled user. Disable the
	// user and invalidate while the loader is paused; the loader must not be
	// allowed to repopulate the cache with its stale snapshot.
	users.mu.Lock()
	stored := users.byID[user.ID]
	stored.Enabled = false
	users.byID[user.ID] = stored
	users.mu.Unlock()
	service.InvalidateUser(user.ID)
	close(blocking.release)
	if err := <-result; err != nil {
		t.Fatalf("in-flight request failed: %v", err)
	}
	if _, err := service.Authenticate(ctx, pair.AccessToken); err == nil {
		t.Fatal("stale in-flight loader repopulated cache for disabled user")
	}
}

func TestRefreshReuseInvalidatesOnlyOwningUserCache(t *testing.T) {
	base, users, sessions, _ := testService(t)
	roles := base.roles.(*fakeRoles)
	roles.mu.Lock()
	roles.perms[2] = []string{"monitor.agent.view"}
	roles.mu.Unlock()
	hash, err := HashPassword("Pwd#12345")
	if err != nil {
		t.Fatal(err)
	}
	bob := users.seed(store.User{
		Domain: "example.com", Username: "bob", DisplayName: "Bob",
		PasswordHash: hash, RoleID: 2, Enabled: true,
	})
	counting := &countingSessions{fakeSessions: sessions}
	service := NewService(base.tokens, users, roles, counting, time.Hour)
	ctx := context.Background()

	_, bobPair, err := service.Login(ctx, bob.Username, "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, bobPair.AccessToken); err != nil {
		t.Fatal(err)
	}
	if got := counting.validates.Load(); got != 1 {
		t.Fatalf("bob initial validations = %d, want 1", got)
	}

	_, alicePair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, alicePair.AccessToken); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Refresh(ctx, alicePair.RefreshToken); err != nil {
		t.Fatal(err)
	}
	// Replaying the rotated token trips reuse detection and revokes every
	// session for alice only.
	if _, _, err := service.Refresh(ctx, alicePair.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("reused refresh error = %v, want ErrInvalidRefreshToken", err)
	}
	beforeBob := counting.validates.Load()
	if _, err := service.Authenticate(ctx, bobPair.AccessToken); err != nil {
		t.Fatalf("unrelated user lost cache hit: %v", err)
	}
	if got := counting.validates.Load(); got != beforeBob {
		t.Fatalf("bob revalidated after another user's refresh replay; validations %d -> %d", beforeBob, got)
	}
}

func TestClaimsCacheExpires(t *testing.T) {
	cache := newClaimsCache()
	claims := &Claims{SessionID: "session-1"}
	expiresAt := time.Now().Add(time.Second)
	cache.put("raw-token", claims, expiresAt)
	if got, ok := cache.get("raw-token", expiresAt.Add(-time.Millisecond)); !ok || got != claims {
		t.Fatalf("valid cached claims = %+v, ok=%v", got, ok)
	}
	if _, ok := cache.get("raw-token", expiresAt); ok {
		t.Fatal("expired claims returned from cache")
	}
}

func BenchmarkAuthenticateCached(b *testing.B) {
	service, _, _, _ := testService(b)
	ctx := context.Background()
	_, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, pair.AccessToken); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := service.Authenticate(ctx, pair.AccessToken); err != nil {
			b.Fatal(err)
		}
	}
}
