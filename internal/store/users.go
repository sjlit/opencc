package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrUserNotFound = errors.New("user not found")
	ErrUserExists   = errors.New("user already exists")
	// ErrLastAdmin is returned when an update or delete would remove the last
	// enabled administrator in a domain.
	ErrLastAdmin = errors.New("at least one enabled administrator is required")
	// ErrUserPrimaryDeviceTaken is returned when a non-empty primary device is already
	// bound to another account in the same domain.
	ErrUserPrimaryDeviceTaken = errors.New("primary device already bound to another user")
)

const (
	UserRoleAdmin      = "admin"
	UserRoleSupervisor = "supervisor"
	UserRoleAgent      = "agent"
)

// User is an API login account. PrimaryDeviceNumber is the default device and
// ACDEnabled controls whether the user may act as an ACD agent.
type User struct {
	ID                  uint64
	Domain              string
	Username            string
	DisplayName         string
	PasswordHash        string
	Role                string
	PrimaryDeviceNumber string
	ACDEnabled          bool
	Enabled             bool
	Revision            uint64
	LastLoginAt         *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type UserRepository struct {
	db *gorm.DB
}

func (s *Store) Users() *UserRepository {
	return &UserRepository{db: s.db}
}

func (r *UserRepository) CreateUser(ctx context.Context, user User) error {
	user.Domain = normalizeFlowDomain(user.Domain)
	user.Username = strings.ToLower(strings.TrimSpace(user.Username))
	if user.Role == "" {
		user.Role = UserRoleAgent
	}
	row := newUserModel(user)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) || isForeignKeyViolation(err) {
			return r.classifyUserWriteError(ctx, r.db.WithContext(ctx), user, err)
		}
		return fmt.Errorf("create user %s/%s: %w", user.Domain, user.Username, err)
	}
	return nil
}

func (r *UserRepository) GetUserByID(ctx context.Context, id uint64) (*User, error) {
	user, err := r.getUserByID(ctx, r.db.WithContext(ctx), id, false)
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (r *UserRepository) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" {
		return nil, ErrUserNotFound
	}
	var row model.User
	err := r.db.WithContext(ctx).Where("username = ?", username).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by username %q: %w", username, err)
	}
	user := userFromModel(row)
	return &user, nil
}

func (r *UserRepository) GetUserByPrimaryDeviceNumber(ctx context.Context, domain, number string) (*User, error) {
	domain = normalizeFlowDomain(domain)
	number = strings.TrimSpace(number)
	if number == "" {
		return nil, ErrUserNotFound
	}
	var row model.User
	err := r.db.WithContext(ctx).
		Where("domain = ? AND primary_device_number = ?", domain, number).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by device %s/%s: %w", domain, number, err)
	}
	user := userFromModel(row)
	return &user, nil
}

type UserListFilter struct {
	Domain  string
	Query   string
	Role    string
	Enabled *bool
	Limit   int
	Offset  int
}

func (r *UserRepository) ListUsersPage(ctx context.Context, filter UserListFilter) ([]User, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.User{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("username")+" OR "+likeClause("display_name")+" OR "+likeClause("primary_device_number")+")", pattern, pattern, pattern)
		}
		if role := strings.TrimSpace(filter.Role); role != "" {
			query = query.Where("role = ?", role)
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count users %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.User
	if err := build().Order("username ASC, id ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list users %s: %w", domain, err)
	}
	result := make([]User, 0, len(rows))
	for _, row := range rows {
		result = append(result, userFromModel(row))
	}
	return result, total, nil
}

func (r *UserRepository) ListUsers(ctx context.Context, domain string) ([]User, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.User
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("username").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list users %s: %w", domain, err)
	}
	result := make([]User, 0, len(rows))
	for _, row := range rows {
		result = append(result, userFromModel(row))
	}
	return result, nil
}

// UpdateUser updates mutable fields. Domain and Username are immutable.
// All user updates are transactional and lock the domain's enabled admins so
// concurrent demotions/disables cannot leave a domain without an admin.
func (r *UserRepository) UpdateUser(ctx context.Context, user User) error {
	duplicate := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
		if user.Revision > 0 && current.Revision != user.Revision {
			return ErrRevisionConflict
		}
		if isActiveAdmin(*current) && !isActiveAdmin(user) && adminCount <= 1 {
			return ErrLastAdmin
		}

		result := tx.Model(&model.User{}).
			Where("id = ?", user.ID).
			Updates(map[string]any{
				"display_name":          user.DisplayName,
				"password_hash":         user.PasswordHash,
				"role":                  user.Role,
				"primary_device_number": nullableString(user.PrimaryDeviceNumber),
				"acd_enabled":           user.ACDEnabled,
				"enabled":               user.Enabled,
				"revision":              gorm.Expr("revision + 1"),
			})
		if result.Error != nil {
			if isDuplicateKey(result.Error) || isForeignKeyViolation(result.Error) {
				duplicate = true
				return result.Error
			}
			return fmt.Errorf("update user %d: %w", user.ID, result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrRevisionConflict
		}
		return nil
	})
	if duplicate {
		// PostgreSQL aborts the transaction after a constraint violation, so
		// classify the constraint only after the transaction has rolled back.
		classifyUser := user
		if classifyUser.Domain == "" {
			if current, loadErr := r.GetUserByID(ctx, user.ID); loadErr == nil {
				classifyUser = *current
			}
		}
		return r.classifyUserWriteError(ctx, r.db.WithContext(ctx), classifyUser, nil)
	}
	return err
}

func (r *UserRepository) DeleteUser(ctx context.Context, id uint64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
		// queue_members.user_id and auth_sessions.user_id use ON DELETE CASCADE.
		result := tx.Where("id = ?", id).Delete(&model.User{})
		if result.Error != nil {
			return fmt.Errorf("delete user %d: %w", id, result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrUserNotFound
		}
		return nil
	})
}

func (r *UserRepository) getUserByID(ctx context.Context, db *gorm.DB, id uint64, forUpdate bool) (*User, error) {
	query := db.WithContext(ctx)
	if forUpdate {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row model.User
	if err := query.Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user %d: %w", id, err)
	}
	user := userFromModel(row)
	return &user, nil
}

func lockEnabledAdmins(ctx context.Context, tx *gorm.DB, domain string) (int64, error) {
	// SELECT ... FOR UPDATE cannot be combined with COUNT on PostgreSQL, so
	// lock the rows by selecting their ids instead.
	query := tx.WithContext(ctx).Model(&model.User{}).
		Where("domain = ? AND role = ? AND enabled = ?", normalizeFlowDomain(domain), UserRoleAdmin, true).
		Order("id").
		Clauses(clause.Locking{Strength: "UPDATE"})
	var ids []uint64
	if err := query.Pluck("id", &ids).Error; err != nil {
		return 0, fmt.Errorf("lock admins %s: %w", domain, err)
	}
	return int64(len(ids)), nil
}

func isActiveAdmin(user User) bool {
	return user.Role == UserRoleAdmin && user.Enabled
}

func (r *UserRepository) classifyUserWriteError(ctx context.Context, db *gorm.DB, user User, cause error) error {
	domain := normalizeFlowDomain(user.Domain)
	var count int64
	if err := db.WithContext(ctx).Model(&model.Domain{}).Where("name = ?", domain).Count(&count).Error; err != nil {
		return fmt.Errorf("classify user domain: %w", err)
	}
	if count == 0 {
		return ErrDomainNotFound
	}
	if user.PrimaryDeviceNumber != "" {
		if err := db.WithContext(ctx).Model(&model.Device{}).
			Where("domain = ? AND number = ?", domain, user.PrimaryDeviceNumber).
			Count(&count).Error; err != nil {
			return fmt.Errorf("classify primary device: %w", err)
		}
		if count == 0 {
			return ErrDeviceNotFound
		}
	}
	if cause != nil && isForeignKeyViolation(cause) {
		return fmt.Errorf("user foreign key: %w", cause)
	}
	return r.classifyUserDuplicate(ctx, db, user)
}

// classifyUserDuplicate maps a unique-key violation to a stable domain error.
// The MySQL driver translates duplicate errors to a sentinel that no longer
// carries the index name, so the constraint is identified with a follow-up
// query instead of driver-specific error text.
func (r *UserRepository) classifyUserDuplicate(ctx context.Context, db *gorm.DB, user User) error {
	var count int64
	if err := db.WithContext(ctx).Model(&model.User{}).
		Where("username = ?", strings.ToLower(strings.TrimSpace(user.Username))).
		Count(&count).Error; err != nil {
		return fmt.Errorf("classify user duplicate: %w", err)
	}
	if count > 0 {
		return ErrUserExists
	}
	if user.PrimaryDeviceNumber != "" {
		if err := db.WithContext(ctx).Model(&model.User{}).
			Where("domain = ? AND primary_device_number = ?", normalizeFlowDomain(user.Domain), user.PrimaryDeviceNumber).
			Count(&count).Error; err != nil {
			return fmt.Errorf("classify user primary device duplicate: %w", err)
		}
		if count > 0 {
			return ErrUserPrimaryDeviceTaken
		}
	}
	return ErrUserExists
}

func (r *UserRepository) CountUsers(ctx context.Context) (int64, error) {
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.User{}).Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

// CountEnabledAdmins returns how many enabled admin accounts exist in a
// domain, optionally excluding one user id.
func (r *UserRepository) CountEnabledAdmins(ctx context.Context, domain string, excludeID uint64) (int64, error) {
	domain = normalizeFlowDomain(domain)
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.User{}).
		Where("domain = ? AND role = ? AND enabled = ? AND id <> ?", domain, UserRoleAdmin, true, excludeID).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count admins %s: %w", domain, err)
	}
	return count, nil
}

func (r *UserRepository) UpdateLastLogin(ctx context.Context, id uint64) error {
	if err := r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ?", id).
		Update("last_login_at", time.Now()).Error; err != nil {
		return fmt.Errorf("update last login %d: %w", id, err)
	}
	return nil
}

func userFromModel(row model.User) User {
	user := User{
		ID:           row.ID,
		Domain:       row.Domain,
		Username:     row.Username,
		DisplayName:  row.DisplayName,
		PasswordHash: row.PasswordHash,
		Role:         row.Role,
		ACDEnabled:   row.ACDEnabled,
		Enabled:      row.Enabled,
		Revision:     row.Revision,
		LastLoginAt:  row.LastLoginAt,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	if row.PrimaryDeviceNumber != nil {
		user.PrimaryDeviceNumber = *row.PrimaryDeviceNumber
	}
	return user
}

func newUserModel(user User) model.User {
	return model.User{
		Domain:              normalizeFlowDomain(user.Domain),
		Username:            strings.ToLower(strings.TrimSpace(user.Username)),
		DisplayName:         user.DisplayName,
		PasswordHash:        user.PasswordHash,
		Role:                user.Role,
		PrimaryDeviceNumber: nullableString(user.PrimaryDeviceNumber),
		ACDEnabled:          user.ACDEnabled,
		Enabled:             user.Enabled,
		Revision:            1,
		LastLoginAt:         user.LastLoginAt,
	}
}
