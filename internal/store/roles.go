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

var ErrRoleRequiresPageView = errors.New("role must grant at least one page view permission")

type Role struct {
	ID          uint64
	Domain      string
	Code        string
	Name        string
	Description string
	Revision    uint64
	Permissions []string
	UserCount   int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type RoleListFilter struct {
	Domain string
	Query  string
	Limit  int
	Offset int
}

type RoleRepository struct {
	db *gorm.DB
}

func (s *Store) Roles() *RoleRepository { return &RoleRepository{db: s.db} }

func (r *RoleRepository) CreateRole(ctx context.Context, role Role) error {
	role.Domain = normalizeFlowDomain(role.Domain)
	role.Code = strings.ToLower(strings.TrimSpace(role.Code))
	role.Name = strings.TrimSpace(role.Name)
	role.Description = strings.TrimSpace(role.Description)
	if role.Code == "" || role.Name == "" {
		return errors.New("role code and name are required")
	}
	perms, err := normalizeRolePermissions(role.Permissions)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		row := model.Role{
			Domain: role.Domain, Code: role.Code, Name: role.Name, Description: role.Description,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateKey(err) || isForeignKeyViolation(err) {
				return r.classifyRoleWriteError(ctx, tx, role, err)
			}
			return fmt.Errorf("create role %s/%s: %w", role.Domain, role.Code, err)
		}
		return replaceRolePermissions(tx, row.ID, perms)
	})
}

func (r *RoleRepository) UpdateRole(ctx context.Context, role Role) error {
	role.Domain = normalizeFlowDomain(role.Domain)
	role.Code = strings.ToLower(strings.TrimSpace(role.Code))
	role.Name = strings.TrimSpace(role.Name)
	role.Description = strings.TrimSpace(role.Description)
	if role.Code == "" || role.Name == "" {
		return errors.New("role code and name are required")
	}
	perms, err := normalizeRolePermissions(role.Permissions)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", role.ID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRoleNotFound
			}
			return fmt.Errorf("load role %d: %w", role.ID, err)
		}
		if current.Domain != role.Domain {
			return ErrRoleNotFound
		}
		if role.Revision == 0 || current.Revision != role.Revision {
			return ErrRevisionConflict
		}
		oldHadManager, err := roleHasPermission(ctx, tx, current.ID, roleManagerPermission)
		if err != nil {
			return err
		}
		newHasManager := containsString(perms, roleManagerPermission)
		result := tx.Model(&model.Role{}).Where("id = ?", role.ID).Updates(map[string]any{
			"code": role.Code, "name": role.Name, "description": role.Description,
			"revision": gorm.Expr("revision + 1"), "updated_at": time.Now(),
		})
		if result.Error != nil {
			if isDuplicateKey(result.Error) {
				return ErrRoleCodeExists
			}
			return fmt.Errorf("update role %d: %w", role.ID, result.Error)
		}
		if err := replaceRolePermissions(tx, role.ID, perms); err != nil {
			return err
		}
		if oldHadManager && !newHasManager {
			return ensureRoleManagerExists(ctx, tx, current.Domain)
		}
		return nil
	})
}

func (r *RoleRepository) DeleteRole(ctx context.Context, id uint64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRoleNotFound
			}
			return fmt.Errorf("load role %d: %w", id, err)
		}
		var users int64
		if err := tx.Model(&model.User{}).Where("role_id = ?", id).Count(&users).Error; err != nil {
			return fmt.Errorf("count role users: %w", err)
		}
		if users > 0 {
			return ErrRoleInUse
		}
		if err := tx.Where("role_id = ?", id).Delete(&model.RolePermission{}).Error; err != nil {
			return fmt.Errorf("delete role permissions: %w", err)
		}
		if err := tx.Where("id = ?", id).Delete(&model.Role{}).Error; err != nil {
			return fmt.Errorf("delete role %d: %w", id, err)
		}
		return nil
	})
}

func (r *RoleRepository) GetRole(ctx context.Context, id uint64) (*Role, error) {
	var row model.Role
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRoleNotFound
		}
		return nil, fmt.Errorf("get role %d: %w", id, err)
	}
	perms, err := r.rolePermissions(ctx, r.db.WithContext(ctx), id)
	if err != nil {
		return nil, err
	}
	var users int64
	if err := r.db.WithContext(ctx).Model(&model.User{}).Where("role_id = ?", id).Count(&users).Error; err != nil {
		return nil, fmt.Errorf("count role users: %w", err)
	}
	role := roleFromModel(row)
	role.Permissions = perms
	role.UserCount = users
	return &role, nil
}

func (r *RoleRepository) GetRoleByCode(ctx context.Context, domain, code string) (*Role, error) {
	var row model.Role
	if err := r.db.WithContext(ctx).Where("domain = ? AND code = ?", normalizeFlowDomain(domain), strings.ToLower(strings.TrimSpace(code))).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRoleNotFound
		}
		return nil, fmt.Errorf("get role by code: %w", err)
	}
	role := roleFromModel(row)
	perms, err := r.rolePermissions(ctx, r.db.WithContext(ctx), row.ID)
	if err != nil {
		return nil, err
	}
	role.Permissions = perms
	return &role, nil
}

func (r *RoleRepository) ListRoles(ctx context.Context, domain string) ([]Role, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Role
	if err := r.db.WithContext(ctx).Where("domain = ?", domain).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list roles %s: %w", domain, err)
	}
	counts, err := r.userCounts(ctx, r.db.WithContext(ctx), domain)
	if err != nil {
		return nil, err
	}
	result := make([]Role, 0, len(rows))
	for _, row := range rows {
		role := roleFromModel(row)
		role.UserCount = counts[row.ID]
		result = append(result, role)
	}
	return result, nil
}

func (r *RoleRepository) ListRolesPage(ctx context.Context, filter RoleListFilter) ([]Role, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		q := r.db.WithContext(ctx).Model(&model.Role{}).Where("domain = ?", domain)
		if text := strings.TrimSpace(filter.Query); text != "" {
			pattern := LikePattern(text)
			q = q.Where("("+likeClause("code")+" OR "+likeClause("name")+")", pattern, pattern)
		}
		return q
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count roles: %w", err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.Role
	if err := build().Order("id ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list roles: %w", err)
	}
	counts, err := r.userCounts(ctx, r.db.WithContext(ctx), domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]Role, 0, len(rows))
	for _, row := range rows {
		role := roleFromModel(row)
		role.UserCount = counts[row.ID]
		result = append(result, role)
	}
	return result, total, nil
}

func (r *RoleRepository) PermissionsForRole(ctx context.Context, roleID uint64) ([]string, error) {
	return r.rolePermissions(ctx, r.db.WithContext(ctx), roleID)
}

func (r *RoleRepository) EnsureBootstrapRole(ctx context.Context, domain, code, name string, permissions []string) (*Role, error) {
	domain = normalizeFlowDomain(domain)
	code = strings.ToLower(strings.TrimSpace(code))
	name = strings.TrimSpace(name)
	perms, err := normalizeRolePermissions(permissions)
	if err != nil {
		return nil, err
	}
	var role Role
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Role
		err := tx.Where("domain = ? AND code = ?", domain, code).First(&row).Error
		if err == nil {
			role = roleFromModel(row)
			loaded, perr := r.rolePermissions(ctx, tx, row.ID)
			if perr != nil {
				return perr
			}
			role.Permissions = loaded
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		now := time.Now()
		row = model.Role{Domain: domain, Code: code, Name: name, Revision: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if err := replaceRolePermissions(tx, row.ID, perms); err != nil {
			return err
		}
		role = roleFromModel(row)
		role.Permissions = perms
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &role, nil
}

func (r *RoleRepository) rolePermissions(ctx context.Context, db *gorm.DB, roleID uint64) ([]string, error) {
	var rows []string
	if err := db.WithContext(ctx).Model(&model.RolePermission{}).
		Where("role_id = ?", roleID).Order("permission_code").Pluck("permission_code", &rows).Error; err != nil {
		return nil, fmt.Errorf("load role permissions %d: %w", roleID, err)
	}
	codes := make([]string, 0, len(rows))
	for _, code := range rows {
		// Catalog removals leave harmless stale rows behind; never surface codes
		// that the running server cannot enforce or validate.
		if authz.Known(code) {
			codes = append(codes, code)
		}
	}
	return codes, nil
}

func (r *RoleRepository) userCounts(ctx context.Context, db *gorm.DB, domain string) (map[uint64]int64, error) {
	type row struct {
		RoleID uint64
		Count  int64
	}
	var rows []row
	if err := db.WithContext(ctx).Model(&model.User{}).
		Select("role_id, count(*) AS count").Where("domain = ?", domain).Group("role_id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count role users: %w", err)
	}
	result := make(map[uint64]int64, len(rows))
	for _, item := range rows {
		result[item.RoleID] = item.Count
	}
	return result, nil
}

func replaceRolePermissions(tx *gorm.DB, roleID uint64, perms []string) error {
	if err := tx.Where("role_id = ?", roleID).Delete(&model.RolePermission{}).Error; err != nil {
		return fmt.Errorf("clear role permissions: %w", err)
	}
	if len(perms) == 0 {
		return nil
	}
	rows := make([]model.RolePermission, 0, len(perms))
	for _, code := range perms {
		rows = append(rows, model.RolePermission{RoleID: roleID, PermissionCode: code})
	}
	if err := tx.Create(&rows).Error; err != nil {
		return fmt.Errorf("write role permissions: %w", err)
	}
	return nil
}

func (r *RoleRepository) classifyRoleWriteError(ctx context.Context, db *gorm.DB, role Role, cause error) error {
	var count int64
	if err := db.WithContext(ctx).Model(&model.Domain{}).Where("name = ?", normalizeFlowDomain(role.Domain)).Count(&count).Error; err != nil {
		return fmt.Errorf("classify role domain: %w", err)
	}
	if count == 0 {
		return ErrDomainNotFound
	}
	if err := db.WithContext(ctx).Model(&model.Role{}).
		Where("domain = ? AND code = ?", normalizeFlowDomain(role.Domain), strings.ToLower(strings.TrimSpace(role.Code))).
		Count(&count).Error; err != nil {
		return fmt.Errorf("classify role duplicate: %w", err)
	}
	if count > 0 {
		return ErrRoleCodeExists
	}
	if cause != nil && isForeignKeyViolation(cause) {
		return fmt.Errorf("role foreign key: %w", cause)
	}
	return ErrRoleCodeExists
}

func normalizeRolePermissions(permissions []string) ([]string, error) {
	perms, err := authz.NormalizeGranted(permissions)
	if err != nil {
		return nil, err
	}
	for _, code := range perms {
		if strings.HasSuffix(code, ".view") {
			return perms, nil
		}
	}
	return nil, ErrRoleRequiresPageView
}

func roleFromModel(row model.Role) Role {
	return Role{
		ID: row.ID, Domain: row.Domain, Code: row.Code, Name: row.Name,
		Description: row.Description, Revision: row.Revision,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
