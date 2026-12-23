package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/store/model"
)

var ErrDomainNotFound = errors.New("domain not found")

// Domain is one tenant boundary row.
type Domain struct {
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type DomainRepository struct {
	db *gorm.DB
}

func (s *Store) Domains() *DomainRepository {
	return &DomainRepository{db: s.db}
}

// Ensure creates missing domains. Names are validated and canonicalized before
// they are written.
func (r *DomainRepository) Ensure(ctx context.Context, names ...string) error {
	seen := make(map[string]struct{}, len(names))
	rows := make([]model.Domain, 0, len(names))
	now := time.Now()
	for _, raw := range names {
		name, err := tenantdomain.Validate(raw)
		if err != nil {
			return err
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		rows = append(rows, model.Domain{Name: name, CreatedAt: now, UpdatedAt: now})
	}
	if len(rows) == 0 {
		return nil
	}
	if err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoNothing: true,
	}).Create(&rows).Error; err != nil {
		return fmt.Errorf("ensure domains: %w", err)
	}
	return nil
}

// Exists reports whether a canonical domain row exists.
func (r *DomainRepository) Exists(ctx context.Context, raw string) (bool, error) {
	name, err := tenantdomain.Validate(raw)
	if err != nil {
		return false, err
	}
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.Domain{}).
		Where("name = ?", name).
		Count(&count).Error; err != nil {
		return false, fmt.Errorf("check domain %s: %w", name, err)
	}
	return count > 0, nil
}

// DomainExists is a convenience check used by runtime entry points.
func (s *Store) DomainExists(ctx context.Context, raw string) (bool, error) {
	return s.Domains().Exists(ctx, raw)
}

// List returns all configured domains ordered by name.
func (r *DomainRepository) List(ctx context.Context) ([]Domain, error) {
	var rows []model.Domain
	if err := r.db.WithContext(ctx).Order("name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list domains: %w", err)
	}
	result := make([]Domain, 0, len(rows))
	for _, row := range rows {
		result = append(result, Domain{Name: row.Name, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
	}
	return result, nil
}

// NormalizeAndValidate exposes the shared canonical domain validation to
// callers that need to distinguish empty/invalid values from storage errors.
func NormalizeAndValidate(raw string) (string, error) {
	return tenantdomain.Validate(strings.TrimSpace(raw))
}
