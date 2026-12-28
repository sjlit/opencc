package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrSessionNotFound = errors.New("session not found")
	ErrSessionExpired  = errors.New("session expired")
	ErrSessionRevoked  = errors.New("session revoked")
	ErrSessionReuse    = errors.New("refresh token reuse detected")
)

// SessionOwnerError wraps a session failure that also revoked every session
// for one user. Callers can errors.Is against the wrapped error and target
// cache invalidation at UserID without clearing unrelated users' state.
type SessionOwnerError struct {
	Err    error
	UserID uint64
}

func (e *SessionOwnerError) Error() string {
	if e == nil || e.Err == nil {
		return "session owner error"
	}
	return e.Err.Error()
}

func (e *SessionOwnerError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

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
	db *gorm.DB
}

func (s *Store) Sessions() *SessionRepository {
	return &SessionRepository{db: s.db}
}

func (r *SessionRepository) CreateSession(ctx context.Context, session AuthSession) error {
	row := model.AuthSession{
		ID:                session.ID,
		UserID:            session.UserID,
		TokenHash:         session.TokenHash,
		PreviousTokenHash: session.PreviousTokenHash,
		UserAgent:         session.UserAgent,
		RemoteAddr:        session.RemoteAddr,
		ExpiresAt:         session.ExpiresAt,
	}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return fmt.Errorf("create session %s: %w", session.ID, err)
	}
	return nil
}

// ValidateSession returns the session and its user only when the session is
// active (not revoked, not expired) and the user is enabled.
func (r *SessionRepository) ValidateSession(ctx context.Context, id string) (*AuthSession, *User, error) {
	var row model.AuthSession
	err := r.db.WithContext(ctx).
		Where("id = ? AND revoked_at IS NULL AND expires_at > ?", id, time.Now()).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrSessionNotFound
		}
		return nil, nil, fmt.Errorf("validate session %s: %w", id, err)
	}
	user, err := r.loadUser(ctx, r.db.WithContext(ctx), row.UserID)
	if err != nil {
		return nil, nil, err
	}
	if !user.Enabled {
		return nil, nil, ErrSessionNotFound
	}
	session := sessionFromModel(row)
	return &session, user, nil
}

// ConsumeRefreshToken validates and rotates a refresh token in one
// transaction. The session id is kept stable so access tokens issued for the
// same session remain valid until their own expiry.
func (r *SessionRepository) ConsumeRefreshToken(ctx context.Context, tokenHash, newTokenHash string) (*AuthSession, *User, error) {
	var (
		resultErr error
		session   AuthSession
		user      *User
	)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AuthSession
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ? OR (previous_token_hash <> '' AND previous_token_hash = ?)", tokenHash, tokenHash).
			First(&row).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSessionNotFound
			}
			return fmt.Errorf("load refresh session: %w", err)
		}
		now := time.Now()
		if row.RevokedAt != nil {
			if err := revokeUserSessions(ctx, tx, row.UserID, ""); err != nil {
				return fmt.Errorf("revoke reused session: %w", err)
			}
			resultErr = &SessionOwnerError{Err: ErrSessionRevoked, UserID: row.UserID}
			return nil
		}
		if !row.ExpiresAt.After(now) {
			return ErrSessionExpired
		}
		if row.PreviousTokenHash != "" && row.PreviousTokenHash == tokenHash {
			if err := revokeUserSessions(ctx, tx, row.UserID, ""); err != nil {
				return fmt.Errorf("revoke reused sessions: %w", err)
			}
			resultErr = &SessionOwnerError{Err: ErrSessionReuse, UserID: row.UserID}
			return nil
		}
		if err := tx.Model(&model.AuthSession{}).
			Where("id = ?", row.ID).
			Updates(map[string]any{
				"previous_token_hash": row.TokenHash,
				"token_hash":          newTokenHash,
				"last_used_at":        now,
			}).Error; err != nil {
			return fmt.Errorf("rotate refresh token: %w", err)
		}
		loaded, err := r.loadUser(ctx, tx, row.UserID)
		if err != nil {
			return err
		}
		if !loaded.Enabled {
			return ErrSessionNotFound
		}
		row.PreviousTokenHash = row.TokenHash
		row.TokenHash = newTokenHash
		row.LastUsedAt = &now
		session = sessionFromModel(row)
		user = loaded
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if resultErr != nil {
		return nil, nil, resultErr
	}
	return &session, user, nil
}

// SessionIDByRefreshToken returns the session id owning a current or previous
// refresh token hash. An unknown token returns an empty id without an error.
func (r *SessionRepository) SessionIDByRefreshToken(ctx context.Context, tokenHash string) (string, error) {
	if tokenHash == "" {
		return "", nil
	}
	var row model.AuthSession
	err := r.db.WithContext(ctx).
		Select("id").
		Where("(token_hash = ? OR (previous_token_hash <> '' AND previous_token_hash = ?))", tokenHash, tokenHash).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("lookup refresh token session: %w", err)
	}
	return row.ID, nil
}

// RevokeRefreshToken revokes the session matching the current or previous
// refresh token hash. Missing tokens are a no-op so logout is idempotent.
func (r *SessionRepository) RevokeRefreshToken(ctx context.Context, tokenHash string) error {
	if tokenHash == "" {
		return nil
	}
	if err := r.db.WithContext(ctx).Model(&model.AuthSession{}).
		Where("(token_hash = ? OR (previous_token_hash <> '' AND previous_token_hash = ?)) AND revoked_at IS NULL",
			tokenHash, tokenHash).
		Updates(map[string]any{"revoked_at": time.Now()}).Error; err != nil {
		return fmt.Errorf("revoke refresh token session: %w", err)
	}
	return nil
}

func (r *SessionRepository) RevokeSession(ctx context.Context, id string) error {
	if err := r.db.WithContext(ctx).Model(&model.AuthSession{}).
		Where("id = ? AND revoked_at IS NULL", id).
		Updates(map[string]any{"revoked_at": time.Now()}).Error; err != nil {
		return fmt.Errorf("revoke session %s: %w", id, err)
	}
	return nil
}

// RevokeUserSessions revokes all sessions for a user except exceptID (which
// may be empty). It is used on password changes, disable and delete.
func (r *SessionRepository) RevokeUserSessions(ctx context.Context, userID uint64, exceptID string) error {
	if err := revokeUserSessions(ctx, r.db.WithContext(ctx), userID, exceptID); err != nil {
		return fmt.Errorf("revoke user sessions %d: %w", userID, err)
	}
	return nil
}

func (r *SessionRepository) DeleteExpiredSessions(ctx context.Context, before time.Time) error {
	// Split the OR into two indexed deletes: the old single statement could not
	// use the expires_at index because revoked_at had no index at all.
	if err := r.db.WithContext(ctx).
		Where("expires_at < ?", before).
		Delete(&model.AuthSession{}).Error; err != nil {
		return fmt.Errorf("delete expired sessions: %w", err)
	}
	if err := r.db.WithContext(ctx).
		Where("revoked_at IS NOT NULL AND revoked_at < ?", before).
		Delete(&model.AuthSession{}).Error; err != nil {
		return fmt.Errorf("delete revoked sessions: %w", err)
	}
	return nil
}

func (r *SessionRepository) loadUser(ctx context.Context, db *gorm.DB, id uint64) (*User, error) {
	var row model.User
	if err := db.WithContext(ctx).Preload("RoleRef").Preload("DepartmentRef").Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("load session user %d: %w", id, err)
	}
	user := userFromModel(row)
	return &user, nil
}

func revokeUserSessions(ctx context.Context, db *gorm.DB, userID uint64, exceptID string) error {
	query := db.WithContext(ctx).Model(&model.AuthSession{}).
		Where("user_id = ? AND revoked_at IS NULL", userID)
	if exceptID != "" {
		query = query.Where("id <> ?", exceptID)
	}
	return query.Updates(map[string]any{"revoked_at": time.Now()}).Error
}

func sessionFromModel(row model.AuthSession) AuthSession {
	return AuthSession{
		ID:                row.ID,
		UserID:            row.UserID,
		TokenHash:         row.TokenHash,
		PreviousTokenHash: row.PreviousTokenHash,
		UserAgent:         row.UserAgent,
		RemoteAddr:        row.RemoteAddr,
		ExpiresAt:         row.ExpiresAt,
		RevokedAt:         row.RevokedAt,
		LastUsedAt:        row.LastUsedAt,
		CreatedAt:         row.CreatedAt,
	}
}
