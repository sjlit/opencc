package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type fakeUsers struct {
	mu        sync.Mutex
	nextID    uint64
	byID      map[uint64]store.User
	byName    map[string]uint64
	lastLogin uint64
}

func newFakeUsers() *fakeUsers {
	return &fakeUsers{
		byID:   make(map[uint64]store.User),
		byName: make(map[string]uint64),
	}
}

func (f *fakeUsers) seed(user store.User) *store.User {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user.ID == 0 {
		f.nextID++
		user.ID = f.nextID
	}
	f.byID[user.ID] = user
	f.byName[user.Username] = user.ID
	result := user
	return &result
}

func (f *fakeUsers) GetUserByID(_ context.Context, id uint64) (*store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, ok := f.byID[id]
	if !ok {
		return nil, store.ErrUserNotFound
	}
	return &user, nil
}

func (f *fakeUsers) GetUserByUsername(_ context.Context, username string) (*store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byName[username]
	if !ok {
		return nil, store.ErrUserNotFound
	}
	user := f.byID[id]
	return &user, nil
}

func (f *fakeUsers) CreateUser(_ context.Context, user store.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byName[user.Username]; ok {
		return store.ErrUserExists
	}
	f.nextID++
	user.ID = f.nextID
	f.byID[user.ID] = user
	f.byName[user.Username] = user.ID
	return nil
}

func (f *fakeUsers) UpdateUser(_ context.Context, user store.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byID[user.ID]; !ok {
		return store.ErrUserNotFound
	}
	f.byID[user.ID] = user
	f.byName[user.Username] = user.ID
	return nil
}

func (f *fakeUsers) CountUsers(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.byID)), nil
}

func (f *fakeUsers) UpdateLastLogin(_ context.Context, id uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLogin = id
	return nil
}

type fakeSessions struct {
	mu        sync.Mutex
	sessions  map[string]*store.AuthSession
	users     *fakeUsers
	revokeErr error
}

func newFakeSessions(users *fakeUsers) *fakeSessions {
	return &fakeSessions{sessions: make(map[string]*store.AuthSession), users: users}
}

func (f *fakeSessions) CreateSession(_ context.Context, session store.AuthSession) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	copy := session
	f.sessions[session.ID] = &copy
	return nil
}

func (f *fakeSessions) ValidateSession(_ context.Context, id string) (*store.AuthSession, *store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.validateLocked(id)
}

func (f *fakeSessions) validateLocked(id string) (*store.AuthSession, *store.User, error) {
	session, ok := f.sessions[id]
	if !ok || session.RevokedAt != nil || !session.ExpiresAt.After(time.Now()) {
		return nil, nil, store.ErrSessionNotFound
	}
	user := f.users.byID[session.UserID]
	if !user.Enabled {
		return nil, nil, store.ErrSessionNotFound
	}
	return session, &user, nil
}

func (f *fakeSessions) SessionIDByRefreshToken(_ context.Context, tokenHash string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, session := range f.sessions {
		if session.TokenHash == tokenHash || (session.PreviousTokenHash != "" && session.PreviousTokenHash == tokenHash) {
			return id, nil
		}
	}
	return "", nil
}

func (f *fakeSessions) RevokeRefreshToken(_ context.Context, tokenHash string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, session := range f.sessions {
		if session.TokenHash == tokenHash || (session.PreviousTokenHash != "" && session.PreviousTokenHash == tokenHash) {
			now := time.Now()
			if session.RevokedAt == nil {
				session.RevokedAt = &now
			}
		}
	}
	return nil
}

func (f *fakeSessions) ConsumeRefreshToken(_ context.Context, tokenHash, newTokenHash string) (*store.AuthSession, *store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var matched *store.AuthSession
	for _, session := range f.sessions {
		if session.TokenHash == tokenHash || (session.PreviousTokenHash != "" && session.PreviousTokenHash == tokenHash) {
			matched = session
			break
		}
	}
	if matched == nil {
		return nil, nil, store.ErrSessionNotFound
	}
	if matched.RevokedAt != nil {
		return nil, nil, &store.SessionOwnerError{Err: store.ErrSessionRevoked, UserID: matched.UserID}
	}
	if !matched.ExpiresAt.After(time.Now()) {
		return nil, nil, store.ErrSessionExpired
	}
	if matched.PreviousTokenHash != "" && matched.PreviousTokenHash == tokenHash {
		now := time.Now()
		for _, session := range f.sessions {
			if session.UserID == matched.UserID && session.RevokedAt == nil {
				session.RevokedAt = &now
			}
		}
		return nil, nil, &store.SessionOwnerError{Err: store.ErrSessionReuse, UserID: matched.UserID}
	}
	matched.PreviousTokenHash = matched.TokenHash
	matched.TokenHash = newTokenHash
	now := time.Now()
	matched.LastUsedAt = &now
	user := f.users.byID[matched.UserID]
	if !user.Enabled {
		return nil, nil, store.ErrSessionNotFound
	}
	return matched, &user, nil
}

func (f *fakeSessions) RevokeSession(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if session, ok := f.sessions[id]; ok {
		now := time.Now()
		session.RevokedAt = &now
	}
	return nil
}

func (f *fakeSessions) RevokeUserSessions(_ context.Context, userID uint64, exceptID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revokeErr != nil {
		return f.revokeErr
	}
	now := time.Now()
	for id, session := range f.sessions {
		if session.UserID == userID && id != exceptID && session.RevokedAt == nil {
			session.RevokedAt = &now
		}
	}
	return nil
}

func (f *fakeSessions) DeleteExpiredSessions(context.Context, time.Time) error { return nil }

type fakeRoles struct {
	mu     sync.Mutex
	nextID uint64
	byID   map[uint64]store.Role
	byCode map[string]uint64
	perms  map[uint64][]string
}

func newFakeRoles() *fakeRoles {
	return &fakeRoles{nextID: 1, byID: map[uint64]store.Role{}, byCode: map[string]uint64{}, perms: map[uint64][]string{}}
}

func (f *fakeRoles) PermissionsForRole(_ context.Context, roleID uint64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.perms[roleID]...), nil
}

func (f *fakeRoles) EnsureBootstrapRole(_ context.Context, domain, code, name string, permissions []string) (*store.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := domain + "/" + code
	if id, ok := f.byCode[key]; ok {
		role := f.byID[id]
		return &role, nil
	}
	id := f.nextID
	f.nextID++
	role := store.Role{ID: id, Domain: domain, Code: code, Name: name, Permissions: append([]string(nil), permissions...)}
	f.byID[id] = role
	f.byCode[key] = id
	f.perms[id] = append([]string(nil), permissions...)
	return &role, nil
}

func testService(t testing.TB) (*Service, *fakeUsers, *fakeSessions, *store.User) {
	t.Helper()
	users := newFakeUsers()
	roles := newFakeRoles()
	roles.perms[1] = []string{"monitor.agent.view"}
	sessions := newFakeSessions(users)
	hash, err := HashPassword("Pwd#12345")
	if err != nil {
		t.Fatal(err)
	}
	user := users.seed(store.User{
		Domain:              "example.com",
		Username:            "alice",
		DisplayName:         "Alice",
		PasswordHash:        hash,
		RoleID:              1,
		PrimaryDeviceNumber: "1001",
		Enabled:             true,
	})
	tokens := NewTokens("test-secret-at-least-32-bytes-long!!", "opencc", "opencc-api", time.Minute)
	service := NewService(tokens, users, roles, sessions, time.Hour)
	return service, users, sessions, user
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncate("你好世界", 4); got != "你" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("hello", 10); got != "hello" {
		t.Fatalf("truncate = %q", got)
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("Pwd#12345")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, "Pwd#12345") {
		t.Fatal("valid password rejected")
	}
	if VerifyPassword(hash, "wrong") {
		t.Fatal("wrong password accepted")
	}
	if err := ValidatePassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
}

func TestJWTIssueAndParse(t *testing.T) {
	tokens := NewTokens("test-secret-at-least-32-bytes-long!!", "opencc", "opencc-api", time.Minute)
	user := store.User{ID: 7, Domain: "example.com", Username: "alice", RoleCode: "agent", PrimaryDeviceNumber: "1001"}
	raw, expiresAt, err := tokens.Issue(user, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := tokens.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if claims.SessionID != "session-1" || claims.Subject != "7" || claims.Domain != "example.com" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if expiresAt.Before(time.Now()) {
		t.Fatal("access token already expired")
	}
	if _, err := NewTokens("another-secret-at-least-32-bytes-xx", "opencc", "opencc-api", time.Minute).Parse(raw); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("wrong secret error = %v", err)
	}
}

func TestJWTExpired(t *testing.T) {
	tokens := NewTokens("test-secret-at-least-32-bytes-long!!", "opencc", "opencc-api", -time.Second)
	raw, _, err := tokens.Issue(store.User{ID: 1, Domain: "example.com", Username: "alice"}, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Parse(raw); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expired token error = %v", err)
	}
}

func TestLoginRefreshLogout(t *testing.T) {
	service, _, _, user := testService(t)
	ctx := context.Background()

	loggedIn, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if loggedIn.ID != user.ID || pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatalf("unexpected login result: %+v %+v", loggedIn, pair)
	}
	principal, err := service.Authenticate(ctx, pair.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if principal.Username != "alice" || principal.Domain != "example.com" || principal.PrimaryDeviceNumber != "1001" {
		t.Fatalf("unexpected principal: %+v", principal)
	}

	if _, _, err := service.Login(ctx, "alice", "wrong", SessionMeta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password error = %v", err)
	}

	_, refreshed, err := service.Refresh(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.RefreshToken == pair.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}
	if _, err := service.Authenticate(ctx, refreshed.AccessToken); err != nil {
		t.Fatal(err)
	}
	// Replaying the rotated token must be rejected and revoke the session.
	if _, _, err := service.Refresh(ctx, pair.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("replayed refresh token error = %v", err)
	}
	if _, err := service.Authenticate(ctx, refreshed.AccessToken); err == nil {
		t.Fatal("session should be revoked after refresh token reuse")
	}

	_, pair2, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	principal, err = service.Authenticate(ctx, pair2.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Logout(ctx, principal.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, pair2.AccessToken); err == nil {
		t.Fatal("access token still valid after logout")
	}
}

func TestPrincipalBySessionReloadsCurrentPermissions(t *testing.T) {
	service, _, _, _ := testService(t)
	ctx := context.Background()
	_, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.Authenticate(ctx, pair.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := service.PrincipalBySession(ctx, principal.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.UserID != principal.UserID || reloaded.Username != "alice" || !reloaded.HasPermission("monitor.agent.view") {
		t.Fatalf("reloaded principal = %+v", reloaded)
	}
	if err := service.Logout(ctx, principal.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.PrincipalBySession(ctx, principal.SessionID); err == nil {
		t.Fatal("revoked session principal must be rejected")
	}
}

func TestChangePassword(t *testing.T) {
	service, _, _, _ := testService(t)
	ctx := context.Background()
	_, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.Authenticate(ctx, pair.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(ctx, principal.UserID, principal.SessionID, "Pwd#12345", "NewPwd#123"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password error = %v", err)
	}
	if _, _, err := service.Login(ctx, "alice", "NewPwd#123", SessionMeta{}); err != nil {
		t.Fatal(err)
	}
}

func TestChangePasswordAbortsWhenSessionRevokeFails(t *testing.T) {
	service, _, sessions, _ := testService(t)
	ctx := context.Background()
	_, pair, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.Authenticate(ctx, pair.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	sessions.revokeErr = errors.New("database unavailable")
	if err := service.ChangePassword(ctx, principal.UserID, principal.SessionID, "Pwd#12345", "NewPwd#123"); err == nil {
		t.Fatal("expected revoke failure")
	}
	if _, _, err := service.Login(ctx, "alice", "Pwd#12345", SessionMeta{}); err != nil {
		t.Fatalf("password should not have changed: %v", err)
	}
}

func TestMiddleware(t *testing.T) {
	service, _, _, _ := testService(t)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, _ := PrincipalFromContext(r.Context())
		w.Header().Set("X-Username", principal.Username)
		w.WriteHeader(http.StatusOK)
	})
	handler := service.Middleware(inner)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", rec.Code)
	}

	_, pair, err := service.Login(context.Background(), "alice", "Pwd#12345", SessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/version", nil)
	req.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Username") != "alice" {
		t.Fatalf("authenticated status=%d username=%q", rec.Code, rec.Header().Get("X-Username"))
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public path status = %d", rec.Code)
	}

	// The event WebSocket upgrade endpoint is public at the middleware layer
	// because it authenticates with a one-time ticket inside the handler.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/events/ws?ticket=x", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("event ws public path status = %d", rec.Code)
	}
	// Ticket issuance still requires the Bearer token.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/events/tickets", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ticket endpoint unauthenticated status = %d", rec.Code)
	}
}

func TestBootstrapCreatesOnlyFirstAdmin(t *testing.T) {
	users := newFakeUsers()
	roles := newFakeRoles()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Bootstrap{
		Domain: "example.com", Username: "admin", Password: "admin12345",
		RoleCode: "admin", RoleName: "Administrator", Permissions: []string{"*"},
	}
	if err := Bootstrap(context.Background(), users, roles, cfg, logger); err != nil {
		t.Fatal(err)
	}
	stored, err := users.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	if stored.RoleID == 0 || !stored.Enabled {
		t.Fatalf("unexpected bootstrap user: %+v", stored)
	}
	cfg.Password = "different123"
	if err := Bootstrap(context.Background(), users, roles, cfg, logger); err != nil {
		t.Fatal(err)
	}
	stored, _ = users.GetUserByUsername(context.Background(), "admin")
	if VerifyPassword(stored.PasswordHash, "different123") {
		t.Fatal("bootstrap overwrote an existing user")
	}
}
