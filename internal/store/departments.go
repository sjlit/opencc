package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrDepartmentNotFound      = errors.New("department not found")
	ErrDepartmentNameExists    = errors.New("department name already exists under parent")
	ErrDepartmentInUse         = errors.New("department has users")
	ErrDepartmentHasChildren   = errors.New("department has children")
	ErrDepartmentCycle         = errors.New("department move would create a cycle")
	ErrDepartmentParentInvalid = errors.New("invalid department parent")
)

type Department struct {
	ID        uint64
	Domain    string
	ParentID  *uint64
	Name      string
	Path      string
	Sort      int
	Revision  uint64
	UserCount int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type DepartmentRepository struct {
	db *gorm.DB
}

func (s *Store) Departments() *DepartmentRepository { return &DepartmentRepository{db: s.db} }

func (r *DepartmentRepository) CreateDepartment(ctx context.Context, dept Department) error {
	dept.Domain = normalizeFlowDomain(dept.Domain)
	dept.Name = strings.TrimSpace(dept.Name)
	if dept.Name == "" || len(dept.Name) > 128 {
		return errors.New("department name is required and must be at most 128 bytes")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDepartmentDomain(ctx, tx, dept.Domain); err != nil {
			return err
		}
		parentPath := "/"
		if dept.ParentID != nil {
			var parent model.Department
			if err := tx.Where("id = ? AND domain = ?", *dept.ParentID, dept.Domain).First(&parent).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrDepartmentParentInvalid
				}
				return fmt.Errorf("load parent department: %w", err)
			}
			parentPath = parent.Path
		}
		if err := ensureSiblingNameFree(tx, dept.Domain, dept.ParentID, dept.Name, 0); err != nil {
			return err
		}
		now := time.Now()
		row := model.Department{
			Domain: dept.Domain, ParentID: dept.ParentID, Name: dept.Name, Path: "",
			Sort: dept.Sort, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			if isForeignKeyViolation(err) {
				return ErrDepartmentParentInvalid
			}
			return fmt.Errorf("create department: %w", err)
		}
		path := parentPath + strconv.FormatUint(row.ID, 10) + "/"
		if err := tx.Model(&model.Department{}).Where("id = ?", row.ID).Update("path", path).Error; err != nil {
			return fmt.Errorf("set department path: %w", err)
		}
		return nil
	})
}

func (r *DepartmentRepository) UpdateDepartment(ctx context.Context, dept Department) error {
	dept.Domain = normalizeFlowDomain(dept.Domain)
	dept.Name = strings.TrimSpace(dept.Name)
	if dept.Name == "" || len(dept.Name) > 128 {
		return errors.New("department name is required and must be at most 128 bytes")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDepartmentDomain(ctx, tx, dept.Domain); err != nil {
			return err
		}
		var current model.Department
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", dept.ID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDepartmentNotFound
			}
			return fmt.Errorf("load department %d: %w", dept.ID, err)
		}
		if current.Domain != dept.Domain {
			return ErrDepartmentNotFound
		}
		if dept.Revision == 0 || current.Revision != dept.Revision {
			return ErrRevisionConflict
		}
		parentPath := "/"
		if dept.ParentID != nil {
			if *dept.ParentID == current.ID {
				return ErrDepartmentCycle
			}
			var parent model.Department
			if err := tx.Where("id = ? AND domain = ?", *dept.ParentID, dept.Domain).First(&parent).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrDepartmentParentInvalid
				}
				return fmt.Errorf("load parent department: %w", err)
			}
			if strings.HasPrefix(parent.Path, current.Path) {
				return ErrDepartmentCycle
			}
			parentPath = parent.Path
		}
		if err := ensureSiblingNameFree(tx, dept.Domain, dept.ParentID, dept.Name, current.ID); err != nil {
			return err
		}
		oldPath := current.Path
		newPath := parentPath + strconv.FormatUint(current.ID, 10) + "/"
		if err := tx.Model(&model.Department{}).Where("id = ?", current.ID).Updates(map[string]any{
			"parent_id": dept.ParentID, "name": dept.Name, "sort": dept.Sort,
			"path": newPath, "revision": gorm.Expr("revision + 1"), "updated_at": time.Now(),
		}).Error; err != nil {
			if isForeignKeyViolation(err) {
				return ErrDepartmentParentInvalid
			}
			return fmt.Errorf("update department %d: %w", current.ID, err)
		}
		if newPath != oldPath {
			var descendants []model.Department
			if err := tx.Where("domain = ? AND path LIKE ? AND id <> ?", dept.Domain, oldPath+"%", current.ID).
				Find(&descendants).Error; err != nil {
				return fmt.Errorf("load department descendants: %w", err)
			}
			for _, item := range descendants {
				updatedPath := newPath + strings.TrimPrefix(item.Path, oldPath)
				if err := tx.Model(&model.Department{}).Where("id = ?", item.ID).Updates(map[string]any{
					"path": updatedPath, "revision": gorm.Expr("revision + 1"), "updated_at": time.Now(),
				}).Error; err != nil {
					return fmt.Errorf("update descendant path: %w", err)
				}
			}
		}
		return nil
	})
}

func (r *DepartmentRepository) DeleteDepartment(ctx context.Context, id uint64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var meta model.Department
		if err := tx.Select("domain").Where("id = ?", id).First(&meta).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDepartmentNotFound
			}
			return fmt.Errorf("load department domain %d: %w", id, err)
		}
		if err := lockDepartmentDomain(ctx, tx, meta.Domain); err != nil {
			return err
		}
		var current model.Department
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDepartmentNotFound
			}
			return fmt.Errorf("load department %d: %w", id, err)
		}
		var children int64
		if err := tx.Model(&model.Department{}).Where("parent_id = ?", id).Count(&children).Error; err != nil {
			return fmt.Errorf("count department children: %w", err)
		}
		if children > 0 {
			return ErrDepartmentHasChildren
		}
		var users int64
		if err := tx.Model(&model.User{}).Where("department_id = ?", id).Count(&users).Error; err != nil {
			return fmt.Errorf("count department users: %w", err)
		}
		if users > 0 {
			return ErrDepartmentInUse
		}
		if err := tx.Where("id = ?", id).Delete(&model.Department{}).Error; err != nil {
			if isForeignKeyViolation(err) {
				return ErrDepartmentInUse
			}
			return fmt.Errorf("delete department %d: %w", id, err)
		}
		return nil
	})
}

func (r *DepartmentRepository) GetDepartment(ctx context.Context, id uint64) (*Department, error) {
	var row model.Department
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDepartmentNotFound
		}
		return nil, fmt.Errorf("get department %d: %w", id, err)
	}
	dept := departmentFromModel(row)
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.User{}).Where("department_id = ?", id).Count(&count).Error; err != nil {
		return nil, fmt.Errorf("count department users: %w", err)
	}
	dept.UserCount = count
	return &dept, nil
}

func (r *DepartmentRepository) ListDepartments(ctx context.Context, domain string) ([]Department, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Department
	if err := r.db.WithContext(ctx).Where("domain = ?", domain).Order("sort ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list departments %s: %w", domain, err)
	}
	type countRow struct {
		DepartmentID uint64
		Count        int64
	}
	var counts []countRow
	if err := r.db.WithContext(ctx).Model(&model.User{}).
		Select("department_id, count(*) AS count").
		Where("domain = ? AND department_id IS NOT NULL", domain).Group("department_id").Scan(&counts).Error; err != nil {
		return nil, fmt.Errorf("count department users: %w", err)
	}
	byDept := make(map[uint64]int64, len(counts))
	for _, item := range counts {
		byDept[item.DepartmentID] = item.Count
	}
	result := make([]Department, 0, len(rows))
	for _, row := range rows {
		dept := departmentFromModel(row)
		dept.UserCount = byDept[row.ID]
		result = append(result, dept)
	}
	return result, nil
}

func ensureSiblingNameFree(tx *gorm.DB, domain string, parentID *uint64, name string, excludeID uint64) error {
	query := tx.Model(&model.Department{}).Where("domain = ? AND name = ?", domain, name)
	if parentID == nil {
		query = query.Where("parent_id IS NULL")
	} else {
		query = query.Where("parent_id = ?", *parentID)
	}
	if excludeID > 0 {
		query = query.Where("id <> ?", excludeID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return fmt.Errorf("check sibling department name: %w", err)
	}
	if count > 0 {
		return ErrDepartmentNameExists
	}
	return nil
}

func lockDepartmentDomain(ctx context.Context, tx *gorm.DB, domain string) error {
	var row model.Domain
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("name = ?", domain).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDomainNotFound
		}
		return fmt.Errorf("lock department domain %s: %w", domain, err)
	}
	return nil
}

func departmentFromModel(row model.Department) Department {
	return Department{
		ID: row.ID, Domain: row.Domain, ParentID: row.ParentID, Name: row.Name,
		Path: row.Path, Sort: row.Sort, Revision: row.Revision,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
