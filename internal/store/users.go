package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrUserNotFound = errors.New("user not found")
	ErrUserExists   = errors.New("user already exists")
	// ErrLastAdmin is returned when an update or delete would remove the last
	// enabled administrator in a domain.
	ErrLastAdmin = errors.New("at least one enabled administrator is required")
	// ErrUserExtensionTaken is returned when a non-empty extension is already
	// bound to another account in the same domain.
	ErrUserExtensionTaken = errors.New("extension already bound to another user")
)

const (
	UserRoleAdmin      = "admin"
	UserRoleSupervisor = "supervisor"
	UserRoleAgent      = "agent"
)

// User is an API login account. Domain and Extension tie the account to a
// tenant and, for agents/supervisors, to a specific SIP extension.
type User struct {
	ID           uint64
	Domain       string
	Username     string
	DisplayName  string
	PasswordHash string
	Role         string
	Extension    string
	Enabled      bool
	Version      uint64
	LastLoginAt  *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type UserRepository struct {
	db *sql.DB
}

func (s *Store) Users() *UserRepository {
	return &UserRepository{db: s.db}
}

func (r *UserRepository) CreateUser(ctx context.Context, user User) error {
	user.Domain = normalizeFlowDomain(user.Domain)
	user.Username = strings.TrimSpace(user.Username)
	if user.Role == "" {
		user.Role = UserRoleAgent
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO users
(domain, username, display_name, password_hash, role, extension, enabled)
VALUES (?, ?, ?, ?, ?, ?, ?)`,
		user.Domain, user.Username, user.DisplayName, user.PasswordHash,
		user.Role, user.Extension, boolInt(user.Enabled))
	if err != nil {
		if mapped := mapUserDuplicate(err); mapped != nil {
			return mapped
		}
		return fmt.Errorf("create user %s/%s: %w", user.Domain, user.Username, err)
	}
	return nil
}

func (r *UserRepository) GetUserByID(ctx context.Context, id uint64) (*User, error) {
	user, err := scanUser(r.db.QueryRowContext(ctx, `
SELECT id, domain, username, display_name, password_hash, role, extension,
       enabled, version, last_login_at, created_at, updated_at
FROM users
WHERE id = ?
LIMIT 1`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user %d: %w", id, err)
	}
	return user, nil
}

func (r *UserRepository) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, ErrUserNotFound
	}
	user, err := scanUser(r.db.QueryRowContext(ctx, `
SELECT id, domain, username, display_name, password_hash, role, extension,
       enabled, version, last_login_at, created_at, updated_at
FROM users
WHERE username = ?
LIMIT 1`, username))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by username %q: %w", username, err)
	}
	return user, nil
}

func (r *UserRepository) ListUsers(ctx context.Context, domain string) ([]User, error) {
	domain = normalizeFlowDomain(domain)
	rows, err := r.db.QueryContext(ctx, `
SELECT id, domain, username, display_name, password_hash, role, extension,
       enabled, version, last_login_at, created_at, updated_at
FROM users
WHERE domain = ?
ORDER BY username`, domain)
	if err != nil {
		return nil, fmt.Errorf("list users %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]User, 0)
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user %s: %w", domain, err)
		}
		result = append(result, *user)
	}
	return result, rows.Err()
}

// UpdateUser updates mutable fields. Domain and Username are immutable.
// All user updates are transactional and lock the domain's enabled admins so
// concurrent demotions/disables cannot leave a domain without an admin.
func (r *UserRepository) UpdateUser(ctx context.Context, user User) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	current, err := r.getUserByID(ctx, tx, user.ID, false)
	if err != nil {
		return err
	}
	adminCount, err := lockEnabledAdmins(ctx, tx, current.Domain)
	if err != nil {
		return err
	}
	current, err = r.getUserByID(ctx, tx, user.ID, true)
	if err != nil {
		return err
	}
	if user.Version > 0 && current.Version != user.Version {
		return ErrVersionConflict
	}
	if isActiveAdmin(*current) && !isActiveAdmin(user) && adminCount <= 1 {
		return ErrLastAdmin
	}

	result, err := tx.ExecContext(ctx, userUpdateQuery(user), userUpdateArgs(user)...)
	if err != nil {
		if mapped := mapUserDuplicate(err); mapped != nil {
			return mapped
		}
		return fmt.Errorf("update user %d: %w", user.ID, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrVersionConflict
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user %d update: %w", user.ID, err)
	}
	return nil
}

func (r *UserRepository) DeleteUser(ctx context.Context, id uint64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	current, err := r.getUserByID(ctx, tx, id, false)
	if err != nil {
		return err
	}
	adminCount, err := lockEnabledAdmins(ctx, tx, current.Domain)
	if err != nil {
		return err
	}
	current, err = r.getUserByID(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if isActiveAdmin(*current) && adminCount <= 1 {
		return ErrLastAdmin
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete user %d: %w", id, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrUserNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user %d delete: %w", id, err)
	}
	return nil
}

func (r *UserRepository) getUserByID(ctx context.Context, q queryer, id uint64, forUpdate bool) (*User, error) {
	query := `
SELECT id, domain, username, display_name, password_hash, role, extension,
       enabled, version, last_login_at, created_at, updated_at
FROM users
WHERE id = ?
LIMIT 1`
	if forUpdate {
		query += " FOR UPDATE"
	}
	user, err := scanUser(q.QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user %d: %w", id, err)
	}
	return user, nil
}

func lockEnabledAdmins(ctx context.Context, tx *sql.Tx, domain string) (int64, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT id FROM users
WHERE domain = ? AND role = ? AND enabled = 1
ORDER BY id
FOR UPDATE`, normalizeFlowDomain(domain), UserRoleAdmin)
	if err != nil {
		return 0, fmt.Errorf("lock admins %s: %w", domain, err)
	}
	defer rows.Close()
	var count int64
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			return 0, fmt.Errorf("scan admin %s: %w", domain, err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate admins %s: %w", domain, err)
	}
	return count, nil
}

func isActiveAdmin(user User) bool {
	return user.Role == UserRoleAdmin && user.Enabled
}

func mapUserDuplicate(err error) error {
	if !isDuplicateKey(err) {
		return nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "uk_users_domain_extension_key") {
		return ErrUserExtensionTaken
	}
	return ErrUserExists
}

func userUpdateQuery(user User) string {
	query := `
UPDATE users
SET display_name = ?, password_hash = ?, role = ?, extension = ?, enabled = ?,
    version = version + 1
WHERE id = ?`
	if user.Version > 0 {
		query += " AND version = ?"
	}
	return query
}

func userUpdateArgs(user User) []any {
	args := []any{
		user.DisplayName, user.PasswordHash, user.Role, user.Extension,
		boolInt(user.Enabled), user.ID,
	}
	if user.Version > 0 {
		args = append(args, user.Version)
	}
	return args
}

func (r *UserRepository) CountUsers(ctx context.Context) (int64, error) {
	var count int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

// CountEnabledAdmins returns how many enabled admin accounts exist in a
// domain, optionally excluding one user id.
func (r *UserRepository) CountEnabledAdmins(ctx context.Context, domain string, excludeID uint64) (int64, error) {
	domain = normalizeFlowDomain(domain)
	var count int64
	if err := r.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM users
WHERE domain = ? AND role = ? AND enabled = 1 AND id <> ?`,
		domain, UserRoleAdmin, excludeID,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count admins %s: %w", domain, err)
	}
	return count, nil
}

func (r *UserRepository) UpdateLastLogin(ctx context.Context, id uint64) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE users SET last_login_at = CURRENT_TIMESTAMP(3) WHERE id = ?`, id); err != nil {
		return fmt.Errorf("update last login %d: %w", id, err)
	}
	return nil
}

func scanUser(row rowScanner) (*User, error) {
	var (
		user        User
		enabled     int
		lastLoginAt sql.NullTime
	)
	if err := row.Scan(
		&user.ID, &user.Domain, &user.Username, &user.DisplayName, &user.PasswordHash,
		&user.Role, &user.Extension, &enabled, &user.Version, &lastLoginAt,
		&user.CreatedAt, &user.UpdatedAt,
	); err != nil {
		return nil, err
	}
	user.Enabled = enabled != 0
	if lastLoginAt.Valid {
		value := lastLoginAt.Time
		user.LastLoginAt = &value
	}
	return &user, nil
}
