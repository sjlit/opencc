package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrSessionNotFound = errors.New("session not found")
	ErrSessionExpired  = errors.New("session expired")
	ErrSessionRevoked  = errors.New("session revoked")
	ErrSessionReuse    = errors.New("refresh token reuse detected")
)

// AuthSession is one login session. Refresh tokens are stored as SHA-256
// hashes only; the raw token is returned to the client once.
type AuthSession struct {
	ID                string
	UserID            uint64
	TokenHash         string
	PreviousTokenHash string
	UserAgent         string
	RemoteAddr        string
	ExpiresAt         time.Time
	RevokedAt         *time.Time
	LastUsedAt        *time.Time
	CreatedAt         time.Time
}

type SessionRepository struct {
	db *sql.DB
}

func (s *Store) Sessions() *SessionRepository {
	return &SessionRepository{db: s.db}
}

func (r *SessionRepository) CreateSession(ctx context.Context, session AuthSession) error {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO auth_sessions
(id, user_id, token_hash, previous_token_hash, user_agent, remote_addr, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.UserID, session.TokenHash, session.PreviousTokenHash,
		session.UserAgent, session.RemoteAddr, session.ExpiresAt)
	if err != nil {
		return fmt.Errorf("create session %s: %w", session.ID, err)
	}
	return nil
}

// ValidateSession returns the session and its user only when the session is
// active (not revoked, not expired) and the user is enabled.
func (r *SessionRepository) ValidateSession(ctx context.Context, id string) (*AuthSession, *User, error) {
	session, err := scanSession(r.db.QueryRowContext(ctx, `
SELECT id, user_id, token_hash, previous_token_hash, user_agent, remote_addr,
       expires_at, revoked_at, last_used_at, created_at
FROM auth_sessions
WHERE id = ? AND revoked_at IS NULL AND expires_at > CURRENT_TIMESTAMP(3)
LIMIT 1`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrSessionNotFound
		}
		return nil, nil, fmt.Errorf("validate session %s: %w", id, err)
	}
	user, err := r.loadUser(ctx, r.db, session.UserID)
	if err != nil {
		return nil, nil, err
	}
	if !user.Enabled {
		return nil, nil, ErrSessionNotFound
	}
	return session, user, nil
}

// ConsumeRefreshToken validates and rotates a refresh token in one
// transaction. The session id is kept stable so access tokens issued for the
// same session remain valid until their own expiry.
func (r *SessionRepository) ConsumeRefreshToken(ctx context.Context, tokenHash, newTokenHash string) (*AuthSession, *User, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	session, err := scanSession(tx.QueryRowContext(ctx, `
SELECT id, user_id, token_hash, previous_token_hash, user_agent, remote_addr,
       expires_at, revoked_at, last_used_at, created_at
FROM auth_sessions
WHERE token_hash = ? OR (previous_token_hash <> '' AND previous_token_hash = ?)
LIMIT 1
FOR UPDATE`, tokenHash, tokenHash))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrSessionNotFound
		}
		return nil, nil, fmt.Errorf("load refresh session: %w", err)
	}
	now := time.Now()
	if session.RevokedAt != nil {
		if err := revokeUserSessions(ctx, tx, session.UserID, ""); err != nil {
			return nil, nil, fmt.Errorf("revoke reused session: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, fmt.Errorf("commit reused session revocation: %w", err)
		}
		return nil, nil, ErrSessionRevoked
	}
	if !session.ExpiresAt.After(now) {
		return nil, nil, ErrSessionExpired
	}
	if session.PreviousTokenHash != "" && session.PreviousTokenHash == tokenHash {
		if err := revokeUserSessions(ctx, tx, session.UserID, ""); err != nil {
			return nil, nil, fmt.Errorf("revoke reused sessions: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, fmt.Errorf("commit reuse revocation: %w", err)
		}
		return nil, nil, ErrSessionReuse
	}
	if _, err = tx.ExecContext(ctx, `
UPDATE auth_sessions
SET previous_token_hash = token_hash, token_hash = ?, last_used_at = CURRENT_TIMESTAMP(3)
WHERE id = ?`, newTokenHash, session.ID); err != nil {
		return nil, nil, fmt.Errorf("rotate refresh token: %w", err)
	}
	user, err := r.loadUser(ctx, tx, session.UserID)
	if err != nil {
		return nil, nil, err
	}
	if !user.Enabled {
		return nil, nil, ErrSessionNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit refresh rotation: %w", err)
	}
	session.PreviousTokenHash = session.TokenHash
	session.TokenHash = newTokenHash
	session.LastUsedAt = &now
	return session, user, nil
}

func (r *SessionRepository) RevokeSession(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, `
UPDATE auth_sessions SET revoked_at = CURRENT_TIMESTAMP(3)
WHERE id = ? AND revoked_at IS NULL`, id); err != nil {
		return fmt.Errorf("revoke session %s: %w", id, err)
	}
	return nil
}

// RevokeUserSessions revokes all sessions for a user except exceptID (which
// may be empty). It is used on password changes, disable and delete.
func (r *SessionRepository) RevokeUserSessions(ctx context.Context, userID uint64, exceptID string) error {
	if err := revokeUserSessions(ctx, r.db, userID, exceptID); err != nil {
		return fmt.Errorf("revoke user sessions %d: %w", userID, err)
	}
	return nil
}

func (r *SessionRepository) DeleteExpiredSessions(ctx context.Context, before time.Time) error {
	if _, err := r.db.ExecContext(ctx, `
DELETE FROM auth_sessions
WHERE expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`, before, before); err != nil {
		return fmt.Errorf("delete expired sessions: %w", err)
	}
	return nil
}

func (r *SessionRepository) loadUser(ctx context.Context, q queryer, id uint64) (*User, error) {
	user, err := scanUser(q.QueryRowContext(ctx, `
SELECT id, domain, username, display_name, password_hash, role, extension,
       enabled, version, last_login_at, created_at, updated_at
FROM users
WHERE id = ?
LIMIT 1`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("load session user %d: %w", id, err)
	}
	return user, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func revokeUserSessions(ctx context.Context, db execer, userID uint64, exceptID string) error {
	query := `UPDATE auth_sessions SET revoked_at = CURRENT_TIMESTAMP(3) WHERE user_id = ? AND revoked_at IS NULL`
	args := []any{userID}
	if exceptID != "" {
		query += ` AND id <> ?`
		args = append(args, exceptID)
	}
	_, err := db.ExecContext(ctx, query, args...)
	return err
}

func scanSession(row rowScanner) (*AuthSession, error) {
	var (
		session    AuthSession
		revokedAt  sql.NullTime
		lastUsedAt sql.NullTime
	)
	if err := row.Scan(
		&session.ID, &session.UserID, &session.TokenHash, &session.PreviousTokenHash,
		&session.UserAgent, &session.RemoteAddr, &session.ExpiresAt, &revokedAt,
		&lastUsedAt, &session.CreatedAt,
	); err != nil {
		return nil, err
	}
	if revokedAt.Valid {
		value := revokedAt.Time
		session.RevokedAt = &value
	}
	if lastUsedAt.Valid {
		value := lastUsedAt.Time
		session.LastUsedAt = &value
	}
	return &session, nil
}
