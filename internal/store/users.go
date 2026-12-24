package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/authz"
	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrUserNotFound = errors.New("user not found")
	ErrUserExists   = errors.New("user already exists")
	// ErrUserPrimaryDeviceTaken is returned when a non-empty primary device is
	// already bound to another account in the same domain.
	ErrUserPrimaryDeviceTaken  = errors.New("primary device already bound to another user")
	ErrRoleNotFound            = errors.New("role not found")
	ErrRoleCodeExists          = errors.New("role code already exists")
	ErrRoleInUse               = errors.New("role is in use")
	ErrLastRoleManager         = errors.New("at least one enabled user with organize.role.edit is required")
	ErrDepartmentNotFound      = errors.New("department not found")
	ErrDepartmentNameExists    = errors.New("department name already exists under parent")
	ErrDepartmentInUse         = errors.New("department has users")
	ErrDepartmentHasChildren   = errors.New("department has children")
	ErrDepartmentCycle         = errors.New("department move would create a cycle")
	ErrDepartmentParentInvalid = errors.New("invalid department parent")
)

const roleManagerPermission = authz.PermOrganizeRoleEdit

// User is an API login account. PrimaryDeviceNumber and ACDEnabled decide
// whether the user can act as an ACD agent on a device.
type User struct {
	ID                  uint64
	Domain              string
	Username            string
	DisplayName         string
	PasswordHash        string
	RoleID              uint64
	RoleCode            string
	RoleName            string
	Permissions         []string
	DepartmentID        *uint64
	DepartmentName      string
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
	if user.RoleID == 0 {
		return ErrRoleNotFound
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
	err := r.db.WithContext(ctx).Preload("RoleRef").Preload("DepartmentRef").
		Where("username = ?", username).First(&row).Error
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
	err := r.db.WithContext(ctx).Preload("RoleRef").Preload("DepartmentRef").
		Where("domain = ? AND primary_device_number = ?", domain, number).First(&row).Error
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
	Domain          string
	Query           string
	RoleID          uint64
	DepartmentID    uint64
	IncludeChildren bool
	Enabled         *bool
	Limit           int
	Offset          int
}

func (r *UserRepository) ListUsersPage(ctx context.Context, filter UserListFilter) ([]User, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	var deptPath string
	if filter.DepartmentID > 0 && filter.IncludeChildren {
		var dept model.Department
		err := r.db.WithContext(ctx).Where("id = ? AND domain = ?", filter.DepartmentID, domain).First(&dept).Error
		if err == nil {
			deptPath = dept.Path
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, fmt.Errorf("load department filter: %w", err)
		} else {
			return []User{}, 0, nil
		}
	}
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.User{}).Where("users.domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("users.username")+" OR "+likeClause("users.display_name")+" OR "+likeClause("users.primary_device_number")+")", pattern, pattern, pattern)
		}
		if filter.RoleID > 0 {
			query = query.Where("users.role_id = ?", filter.RoleID)
		}
		if filter.DepartmentID > 0 {
			if filter.IncludeChildren && deptPath != "" {
				query = query.Where("users.department_id IN (?)",
					r.db.WithContext(ctx).Model(&model.Department{}).Select("id").
						Where("domain = ? AND path LIKE ?", domain, deptPath+"%"))
			} else {
				query = query.Where("users.department_id = ?", filter.DepartmentID)
			}
		}
		if filter.Enabled != nil {
			query = query.Where("users.enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count users %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.User
	if err := build().Preload("RoleRef").Preload("DepartmentRef").
		Order("users.username ASC, users.id ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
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
	if err := r.db.WithContext(ctx).Preload("RoleRef").Preload("DepartmentRef").
		Where("domain = ?", domain).Order("username").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list users %s: %w", domain, err)
	}
	result := make([]User, 0, len(rows))
	for _, row := range rows {
		result = append(result, userFromModel(row))
	}
	return result, nil
}

func (r *UserRepository) UpdateUser(ctx context.Context, user User) error {
	duplicate := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := r.getUserByID(ctx, tx, user.ID, true)
		if err != nil {
			return err
		}
		if user.Revision > 0 && current.Revision != user.Revision {
			return ErrRevisionConflict
		}
		wasManager := false
		if current.Enabled {
			wasManager, err = roleHasPermission(ctx, tx, current.RoleID, roleManagerPermission)
			if err != nil {
				return err
			}
		}
		result := tx.Model(&model.User{}).
			Where("id = ?", user.ID).
			Updates(map[string]any{
				"display_name":          user.DisplayName,
				"password_hash":         user.PasswordHash,
				"role_id":               user.RoleID,
				"department_id":         user.DepartmentID,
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
		if wasManager {
			stillManager := false
			if user.Enabled {
				stillManager, err = roleHasPermission(ctx, tx, user.RoleID, roleManagerPermission)
				if err != nil {
					return err
				}
			}
			if !stillManager {
				if err := ensureRoleManagerExists(ctx, tx, current.Domain); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if duplicate {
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
		current, err := r.getUserByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		wasManager := false
		if current.Enabled {
			wasManager, err = roleHasPermission(ctx, tx, current.RoleID, roleManagerPermission)
			if err != nil {
				return err
			}
		}
		result := tx.Where("id = ?", id).Delete(&model.User{})
		if result.Error != nil {
			return fmt.Errorf("delete user %d: %w", id, result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrUserNotFound
		}
		if wasManager {
			return ensureRoleManagerExists(ctx, tx, current.Domain)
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
	if err := query.Preload("RoleRef").Preload("DepartmentRef").Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user %d: %w", id, err)
	}
	user := userFromModel(row)
	return &user, nil
}

func roleHasPermission(ctx context.Context, db *gorm.DB, roleID uint64, code string) (bool, error) {
	if roleID == 0 {
		return false, nil
	}
	var count int64
	if err := db.WithContext(ctx).Model(&model.RolePermission{}).
		Where("role_id = ? AND permission_code = ?", roleID, code).Count(&count).Error; err != nil {
		return false, fmt.Errorf("check role permission: %w", err)
	}
	return count > 0, nil
}

func ensureRoleManagerExists(ctx context.Context, tx *gorm.DB, domain string) error {
	var ids []uint64
	sub := tx.WithContext(ctx).Model(&model.RolePermission{}).Select("role_id").Where("permission_code = ?", roleManagerPermission)
	err := tx.WithContext(ctx).Model(&model.User{}).
		Where("domain = ? AND enabled = ?", normalizeFlowDomain(domain), true).
		Where("role_id IN (?)", sub).
		Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("id", &ids).Error
	if err != nil {
		return fmt.Errorf("lock role managers %s: %w", domain, err)
	}
	if len(ids) == 0 {
		return ErrLastRoleManager
	}
	return nil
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
	if user.RoleID > 0 {
		if err := db.WithContext(ctx).Model(&model.Role{}).
			Where("id = ? AND domain = ?", user.RoleID, domain).Count(&count).Error; err != nil {
			return fmt.Errorf("classify user role: %w", err)
		}
		if count == 0 {
			return ErrRoleNotFound
		}
	} else {
		return ErrRoleNotFound
	}
	if user.DepartmentID != nil && *user.DepartmentID > 0 {
		if err := db.WithContext(ctx).Model(&model.Department{}).
			Where("id = ? AND domain = ?", *user.DepartmentID, domain).Count(&count).Error; err != nil {
			return fmt.Errorf("classify user department: %w", err)
		}
		if count == 0 {
			return ErrDepartmentNotFound
		}
	}
	if user.PrimaryDeviceNumber != "" {
		if err := db.WithContext(ctx).Model(&model.Device{}).
			Where("domain = ? AND number = ?", domain, user.PrimaryDeviceNumber).Count(&count).Error; err != nil {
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

func (r *UserRepository) classifyUserDuplicate(ctx context.Context, db *gorm.DB, user User) error {
	var count int64
	if err := db.WithContext(ctx).Model(&model.User{}).
		Where("username = ?", strings.ToLower(strings.TrimSpace(user.Username))).Count(&count).Error; err != nil {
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

func (r *UserRepository) UpdateLastLogin(ctx context.Context, id uint64) error {
	if err := r.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", id).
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
		RoleID:       row.RoleID,
		DepartmentID: row.DepartmentID,
		ACDEnabled:   row.ACDEnabled,
		Enabled:      row.Enabled,
		Revision:     row.Revision,
		LastLoginAt:  row.LastLoginAt,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	if row.RoleRef != nil {
		user.RoleCode = row.RoleRef.Code
		user.RoleName = row.RoleRef.Name
	}
	if row.DepartmentRef != nil {
		user.DepartmentName = row.DepartmentRef.Name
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
		RoleID:              user.RoleID,
		DepartmentID:        user.DepartmentID,
		PrimaryDeviceNumber: nullableString(user.PrimaryDeviceNumber),
		ACDEnabled:          user.ACDEnabled,
		Enabled:             user.Enabled,
		Revision:            1,
		LastLoginAt:         user.LastLoginAt,
	}
}
