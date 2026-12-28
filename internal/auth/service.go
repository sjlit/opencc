package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/identity"
)

var (
	ErrInvalidCredentials  = errors.New("invalid username or password")
	ErrInvalidRefreshToken = errors.New("invalid refresh token")
)

type UserRepository interface {
	GetUserByID(ctx context.Context, id uint64) (*identity.User, error)
	GetUserByUsername(ctx context.Context, username string) (*identity.User, error)
	CreateUser(ctx context.Context, user identity.User) error
	UpdateUser(ctx context.Context, user identity.User) error
	CountUsers(ctx context.Context) (int64, error)
	UpdateLastLogin(ctx context.Context, id uint64) error
}

// PermissionsRepository loads the granted permission codes for a role.
type PermissionsRepository interface {
	PermissionsForRole(ctx context.Context, roleID uint64) ([]string, error)
}

type SessionRepository interface {
	CreateSession(ctx context.Context, session identity.AuthSession) error
	ValidateSession(ctx context.Context, id string) (*identity.AuthSession, *identity.User, error)
	ConsumeRefreshToken(ctx context.Context, tokenHash, newTokenHash string) (*identity.AuthSession, *identity.User, error)
	RevokeSession(ctx context.Context, id string) error
	RevokeRefreshToken(ctx context.Context, tokenHash string) error
	SessionIDByRefreshToken(ctx context.Context, tokenHash string) (string, error)
	RevokeUserSessions(ctx context.Context, userID uint64, exceptID string) error
	DeleteExpiredSessions(ctx context.Context, before time.Time) error
}

type TokenPair struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int64  `json:"refresh_expires_in"`
}

type SessionMeta struct {
	UserAgent  string
	RemoteAddr string
}

type Service struct {
	tokens     *Tokens
	users      UserRepository
	roles      PermissionsRepository
	sessions   SessionRepository
	refreshTTL time.Duration
	cache      *principalCache
	claims     *claimsCache
}

func NewService(tokens *Tokens, users UserRepository, roles PermissionsRepository, sessions SessionRepository, refreshTTL time.Duration) *Service {
	return &Service{
		tokens:     tokens,
		users:      users,
		roles:      roles,
		sessions:   sessions,
		refreshTTL: refreshTTL,
		cache:      newPrincipalCache(),
		claims:     newClaimsCache(),
	}
}

func (s *Service) Login(ctx context.Context, username, password string, meta SessionMeta) (*identity.User, TokenPair, error) {
	user, err := s.users.GetUserByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, identity.ErrUserNotFound) {
			CompareDummyPassword(password)
			return nil, TokenPair{}, ErrInvalidCredentials
		}
		return nil, TokenPair{}, err
	}
	if !VerifyPassword(user.PasswordHash, password) || !user.Enabled {
		return nil, TokenPair{}, ErrInvalidCredentials
	}

	refreshToken, refreshHash, err := newRefreshToken()
	if err != nil {
		return nil, TokenPair{}, err
	}
	sessionID := uuid.NewString()
	expiresAt := time.Now().Add(s.refreshTTL)
	if err := s.sessions.CreateSession(ctx, identity.AuthSession{
		ID:         sessionID,
		UserID:     user.ID,
		TokenHash:  refreshHash,
		UserAgent:  truncate(meta.UserAgent, 255),
		RemoteAddr: truncate(meta.RemoteAddr, 64),
		ExpiresAt:  expiresAt,
	}); err != nil {
		return nil, TokenPair{}, err
	}

	accessToken, _, err := s.tokens.Issue(*user, sessionID)
	if err != nil {
		_ = s.sessions.RevokeSession(ctx, sessionID)
		return nil, TokenPair{}, err
	}
	_ = s.users.UpdateLastLogin(ctx, user.ID)
	if err := s.withPermissions(ctx, user); err != nil {
		return nil, TokenPair{}, err
	}

	return user, TokenPair{
		AccessToken:      accessToken,
		TokenType:        "Bearer",
		ExpiresIn:        int64(s.tokens.accessTTL / time.Second),
		RefreshToken:     refreshToken,
		RefreshExpiresIn: int64(s.refreshTTL / time.Second),
	}, nil
}

func (s *Service) Refresh(ctx context.Context, refreshToken string) (*identity.User, TokenPair, error) {
	if refreshToken == "" {
		return nil, TokenPair{}, ErrInvalidRefreshToken
	}
	newToken, newHash, err := newRefreshToken()
	if err != nil {
		return nil, TokenPair{}, err
	}
	session, user, err := s.sessions.ConsumeRefreshToken(ctx, hashToken(refreshToken), newHash)
	if err != nil {
		// A revoked or replayed refresh token revokes every session for its
		// owning user inside ConsumeRefreshToken. Invalidate only that user so
		// unrelated tenants' cached principals stay warm. The fallback keeps
		// safety for repository implementations that do not return the owner.
		var ownerErr *identity.SessionOwnerError
		if errors.As(err, &ownerErr) && ownerErr.UserID != 0 {
			s.cache.invalidateUser(ownerErr.UserID, "")
		} else if errors.Is(err, identity.ErrSessionRevoked) || errors.Is(err, identity.ErrSessionReuse) {
			s.cache.invalidateAll()
		}
		if errors.Is(err, identity.ErrSessionNotFound) ||
			errors.Is(err, identity.ErrSessionExpired) ||
			errors.Is(err, identity.ErrSessionRevoked) ||
			errors.Is(err, identity.ErrSessionReuse) ||
			errors.Is(err, identity.ErrUserNotFound) {
			return nil, TokenPair{}, ErrInvalidRefreshToken
		}
		return nil, TokenPair{}, err
	}
	// Rotation keeps the session id, but the user's role or profile may have
	// changed since the principal was cached. Force the next request to
	// reload it from the authoritative identity.
	s.cache.invalidateSession(session.ID)
	accessToken, _, err := s.tokens.Issue(*user, session.ID)
	if err != nil {
		_ = s.sessions.RevokeSession(ctx, session.ID)
		s.cache.invalidateSession(session.ID)
		return nil, TokenPair{}, err
	}
	if err := s.withPermissions(ctx, user); err != nil {
		return nil, TokenPair{}, err
	}
	return user, TokenPair{
		AccessToken:      accessToken,
		TokenType:        "Bearer",
		ExpiresIn:        int64(s.tokens.accessTTL / time.Second),
		RefreshToken:     newToken,
		RefreshExpiresIn: int64(time.Until(session.ExpiresAt).Seconds()),
	}, nil
}

// CleanupSessions deletes sessions expired or revoked before the given time.
// It runs from a background janitor instead of the login path so credential
// requests never trigger a table-wide cleanup.
func (s *Service) CleanupSessions(ctx context.Context, before time.Time) error {
	if s == nil || s.sessions == nil {
		return nil
	}
	return s.sessions.DeleteExpiredSessions(ctx, before)
}

func (s *Service) Authenticate(ctx context.Context, rawToken string) (Principal, error) {
	now := time.Now()
	claims, ok := s.claims.get(rawToken, now)
	if !ok {
		parsed, err := s.tokens.Parse(rawToken)
		if err != nil {
			return Principal{}, err
		}
		claims = parsed
		if claims.ExpiresAt != nil {
			s.claims.put(rawToken, claims, claims.ExpiresAt.Time)
		}
	}
	principal, err := s.principalForSession(ctx, claims.SessionID)
	if err != nil {
		return Principal{}, err
	}
	if strconv.FormatUint(principal.UserID, 10) != claims.Subject {
		return Principal{}, ErrTokenInvalid
	}
	return principal, nil
}

// PrincipalBySession reloads the current principal for an active session.
// Media endpoints authenticated by ticket use it to re-check current role
// permissions and account state without an access token in the URL.
func (s *Service) PrincipalBySession(ctx context.Context, sessionID string) (Principal, error) {
	return s.principalForSession(ctx, sessionID)
}

func (s *Service) principalForSession(ctx context.Context, sessionID string) (Principal, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return Principal{}, ErrTokenInvalid
	}
	now := time.Now()
	if principal, ok := s.cache.get(sessionID, now); ok {
		return principal, nil
	}
	generation := s.cache.loadGeneration()
	session, user, err := s.sessions.ValidateSession(ctx, sessionID)
	if err != nil {
		if errors.Is(err, identity.ErrSessionNotFound) || errors.Is(err, identity.ErrUserNotFound) {
			return Principal{}, ErrTokenInvalid
		}
		return Principal{}, err
	}
	if err := s.withPermissions(ctx, user); err != nil {
		return Principal{}, err
	}
	permissions := make(map[string]struct{}, len(user.Permissions))
	for _, code := range user.Permissions {
		permissions[code] = struct{}{}
	}
	principal := Principal{
		UserID:              user.ID,
		Username:            user.Username,
		DisplayName:         user.DisplayName,
		Domain:              user.Domain,
		RoleID:              user.RoleID,
		RoleCode:            user.RoleCode,
		RoleName:            user.RoleName,
		DepartmentID:        user.DepartmentID,
		DepartmentName:      user.DepartmentName,
		Permissions:         permissions,
		PrimaryDeviceNumber: user.PrimaryDeviceNumber,
		Enabled:             user.Enabled,
		SessionID:           session.ID,
	}
	if session.ExpiresAt.After(now) {
		expiresAt := session.ExpiresAt
		if maxTTL := now.Add(principalCacheTTL); expiresAt.After(maxTTL) {
			expiresAt = maxTTL
		}
		s.cache.put(sessionID, principal, expiresAt, generation)
	}
	return principal, nil
}

func (s *Service) withPermissions(ctx context.Context, user *identity.User) error {
	user.Permissions = []string{}
	if s.roles == nil {
		return nil
	}
	codes, err := s.roles.PermissionsForRole(ctx, user.RoleID)
	if err != nil {
		return err
	}
	user.Permissions = codes
	return nil
}

func (s *Service) Logout(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	// Clear both before and after the database write. Pre-invalidation stops
	// a slow request from caching the outgoing state after commit; the second
	// pass removes anything a concurrent loader inserted during the write.
	s.cache.invalidateSession(sessionID)
	if err := s.sessions.RevokeSession(ctx, sessionID); err != nil {
		return err
	}
	s.cache.invalidateSession(sessionID)
	return nil
}

// InvalidateSession removes a single session from the authentication cache.
// Callers use it after mutating session state outside the session repository.
func (s *Service) InvalidateSession(sessionID string) {
	if s == nil {
		return
	}
	s.cache.invalidateSession(sessionID)
}

// InvalidateUser removes cached principals for a user. It must be called
// after any user profile, role, enabled-state or password change succeeds.
func (s *Service) InvalidateUser(userID uint64) {
	if s == nil {
		return
	}
	s.cache.invalidateUser(userID, "")
}

// InvalidateRole removes cached principals for every session holding the role.
// It must be called after a role's permissions or metadata change.
func (s *Service) InvalidateRole(roleID uint64) {
	if s == nil {
		return
	}
	s.cache.invalidateRole(roleID)
}

// LogoutRefreshToken revokes the session that owns a raw refresh token. It is
// used by the embedded console whose refresh token lives only in an HttpOnly
// cookie; the operation is idempotent and does not rotate the token.
func (s *Service) LogoutRefreshToken(ctx context.Context, refreshToken string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil
	}
	tokenHash := hashToken(refreshToken)
	sessionID, lookupErr := s.sessions.SessionIDByRefreshToken(ctx, tokenHash)
	invalidate := func() {
		switch {
		case lookupErr != nil:
			// The session id could not be resolved. Clear all entries rather
			// than risk keeping the logged-out session cached.
			s.cache.invalidateAll()
		case sessionID != "":
			s.cache.invalidateSession(sessionID)
		}
	}
	invalidate()
	if err := s.sessions.RevokeRefreshToken(ctx, tokenHash); err != nil {
		return err
	}
	invalidate()
	return nil
}

// SessionIDForRefreshToken resolves the session owning a raw refresh token so
// long-lived push connections can be closed on console logout.
func (s *Service) SessionIDForRefreshToken(ctx context.Context, refreshToken string) (string, error) {
	if s == nil || strings.TrimSpace(refreshToken) == "" {
		return "", nil
	}
	return s.sessions.SessionIDByRefreshToken(ctx, hashToken(strings.TrimSpace(refreshToken)))
}

// ValidateSessionID reports whether a session is still active and its user is
// still enabled. Realtime push uses it to close revoked connections.
func (s *Service) ValidateSessionID(ctx context.Context, sessionID string) bool {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	_, _, err := s.sessions.ValidateSession(ctx, sessionID)
	if err == nil {
		return true
	}
	// Transient database failures must not disconnect healthy clients; the
	// next validation tick retries. Only authoritative revocation/disable
	// errors close the connection.
	if errors.Is(err, identity.ErrSessionNotFound) || errors.Is(err, identity.ErrUserNotFound) {
		return false
	}
	return true
}

// RevokeUserSessions invalidates all sessions for a user, optionally keeping
// one session id (for example the current admin session).
func (s *Service) RevokeUserSessions(ctx context.Context, userID uint64, exceptSessionID string) error {
	s.cache.invalidateUser(userID, exceptSessionID)
	if err := s.sessions.RevokeUserSessions(ctx, userID, exceptSessionID); err != nil {
		return err
	}
	s.cache.invalidateUser(userID, exceptSessionID)
	return nil
}

func (s *Service) ChangePassword(ctx context.Context, userID uint64, currentSessionID, oldPassword, newPassword string) error {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if !VerifyPassword(user.PasswordHash, oldPassword) {
		return ErrInvalidCredentials
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	// Revoke other sessions first. If this fails we abort before changing the
	// password, so a stale session can never survive a password change.
	s.cache.invalidateUser(user.ID, currentSessionID)
	if err := s.sessions.RevokeUserSessions(ctx, user.ID, currentSessionID); err != nil {
		return err
	}
	s.cache.invalidateUser(user.ID, currentSessionID)
	user.PasswordHash = hash
	return s.users.UpdateUser(ctx, *user)
}

func newRefreshToken() (string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate refresh token: %w", err)
	}
	raw := "oc_" + base64.RawURLEncoding.EncodeToString(buf)
	return raw, hashToken(raw), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	value = value[:max]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}
