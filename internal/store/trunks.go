package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/routing"
	"github.com/sjlit/opencc/internal/store/model"
)

type TrunkRepository struct {
	db *gorm.DB
}

func (s *Store) Trunks() *TrunkRepository {
	return &TrunkRepository{db: s.db}
}

func (r *TrunkRepository) GetTrunk(ctx context.Context, domain, name string) (*Trunk, error) {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrTrunkNotFound
	}
	var row model.Trunk
	err := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTrunkNotFound
		}
		return nil, fmt.Errorf("get trunk %s/%s: %w", domain, name, err)
	}
	trunk := trunkFromModel(row)
	return &trunk, nil
}

func (r *TrunkRepository) ListTrunks(ctx context.Context, domain string) ([]Trunk, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list trunks %s: %w", domain, err)
	}
	return trunksFromModels(rows), nil
}

func (r *TrunkRepository) ListTrunksPage(ctx context.Context, filter TrunkListFilter) ([]Trunk, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.Trunk{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("name")+" OR "+likeClause("gateway_name")+" OR "+likeClause("proxy")+" OR "+likeClause("caller_id_number")+")", pattern, pattern, pattern, pattern)
		}
		if mode := strings.TrimSpace(filter.TrunkMode); mode != "" {
			query = query.Where("trunk_mode = ?", mode)
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count trunks %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.Trunk
	if err := build().Order("name ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list trunks %s: %w", domain, err)
	}
	return trunksFromModels(rows), total, nil
}

func (r *TrunkRepository) ListRemoteRegisters(ctx context.Context, domain string) ([]Trunk, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND trunk_mode = ? AND enabled = ?", domain, string(TrunkModeRemoteRegister), true).
		Order("register_user").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list remote-register trunks %s: %w", domain, err)
	}
	return trunksFromModels(rows), nil
}

func (r *TrunkRepository) GetRemoteRegister(ctx context.Context, domain, user string) (*Trunk, error) {
	domain = normalizeFlowDomain(domain)
	user = strings.TrimSpace(user)
	if user == "" {
		return nil, ErrTrunkNotFound
	}
	var row model.Trunk
	err := r.db.WithContext(ctx).
		Where("domain = ? AND trunk_mode = ? AND register_user = ? AND enabled = ?",
			domain, string(TrunkModeRemoteRegister), user, true).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTrunkNotFound
		}
		return nil, fmt.Errorf("get remote-register trunk %s/%s: %w", domain, user, err)
	}
	trunk := trunkFromModel(row)
	return &trunk, nil
}

func (r *TrunkRepository) CreateTrunk(ctx context.Context, trunk Trunk) error {
	if err := routing.NormalizeTrunk(&trunk); err != nil {
		return err
	}
	if err := r.ensureDirectoryAvailable(ctx, trunk, ""); err != nil {
		return err
	}
	if err := r.ensureGatewayAvailable(ctx, r.db.WithContext(ctx), trunk, ""); err != nil {
		return err
	}
	row := newTrunkModel(trunk)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return ErrTrunkExists
		}
		if mapped := classifyDomainError(ctx, r.db, trunk.Domain, err); mapped != nil {
			return mapped
		}
		return fmt.Errorf("create trunk %s/%s: %w", trunk.Domain, trunk.Name, err)
	}
	return nil
}

func (r *TrunkRepository) UpdateTrunk(ctx context.Context, trunk Trunk) error {
	if err := routing.NormalizeTrunk(&trunk); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Trunk
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "revision").
			Where("domain = ? AND name = ?", trunk.Domain, trunk.Name).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTrunkNotFound
			}
			return err
		}
		if trunk.Revision > 0 && trunk.Revision != row.Revision {
			return ErrRevisionConflict
		}
		if err := r.ensureDirectoryAvailableTx(ctx, tx, trunk, trunk.Name); err != nil {
			return err
		}
		if err := r.ensureGatewayAvailable(ctx, tx, trunk, trunk.Name); err != nil {
			return err
		}
		result := tx.Model(&model.Trunk{}).Where("id = ?", row.ID).
			Updates(map[string]any{
				"trunk_mode":        string(trunk.TrunkMode),
				"profile":           trunk.Profile,
				"gateway_name":      trunk.GatewayName,
				"proxy":             trunk.Proxy,
				"transport":         trunk.Transport,
				"username":          trunk.Username,
				"password":          trunk.Password,
				"from_domain":       trunk.FromDomain,
				"from_user":         trunk.FromUser,
				"register_user":     trunk.RegisterUser,
				"register_password": trunk.RegisterPassword,
				"caller_id_name":    trunk.CallerIDName,
				"caller_id_number":  trunk.CallerIDNumber,
				"expire_seconds":    trunk.ExpireSeconds,
				"retry_seconds":     trunk.RetrySeconds,
				"codec_prefs":       trunk.CodecPrefs,
				"enabled":           trunk.Enabled,
				"revision":          gorm.Expr("revision + 1"),
			})
		if result.Error != nil {
			if mapped := classifyDomainError(ctx, tx, trunk.Domain, result.Error); mapped != nil {
				return mapped
			}
			return fmt.Errorf("update trunk %s/%s: %w", trunk.Domain, trunk.Name, result.Error)
		}
		return nil
	})
}

func (r *TrunkRepository) DeleteTrunk(ctx context.Context, domain, name string) error {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	var references int64
	if err := r.db.WithContext(ctx).Model(&model.OutboundRoute{}).
		Where("domain = ? AND trunk_name = ?", domain, name).
		Count(&references).Error; err != nil {
		return fmt.Errorf("check trunk references %s/%s: %w", domain, name, err)
	}
	if references > 0 {
		return ErrTrunkInUse
	}
	result := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		Delete(&model.Trunk{})
	if result.Error != nil {
		if isForeignKeyViolation(result.Error) {
			return ErrTrunkInUse
		}
		return fmt.Errorf("delete trunk %s/%s: %w", domain, name, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrTrunkNotFound
	}
	return nil
}

func (r *TrunkRepository) ensureGatewayAvailable(ctx context.Context, db *gorm.DB, trunk Trunk, selfName string) error {
	if trunk.TrunkMode != TrunkModePeer && trunk.TrunkMode != TrunkModeRegister {
		return nil
	}
	var count int64
	if err := db.WithContext(ctx).Model(&model.Trunk{}).
		Where("profile = ? AND gateway_name = ? AND name <> ?", trunk.Profile, trunk.GatewayName, selfName).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check gateway name conflict %s: %w", trunk.GatewayName, err)
	}
	if count > 0 {
		return ErrTrunkExists
	}
	return nil
}

func (r *TrunkRepository) ensureDirectoryAvailable(ctx context.Context, trunk Trunk, selfName string) error {
	return r.ensureDirectoryAvailableTx(ctx, r.db.WithContext(ctx), trunk, selfName)
}

func (r *TrunkRepository) ensureDirectoryAvailableTx(ctx context.Context, db *gorm.DB, trunk Trunk, selfName string) error {
	if trunk.TrunkMode != TrunkModeRemoteRegister {
		return nil
	}
	var count int64
	if err := db.WithContext(ctx).Model(&model.Device{}).
		Where("domain = ? AND number = ?", trunk.Domain, trunk.RegisterUser).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check device conflict %s/%s: %w", trunk.Domain, trunk.RegisterUser, err)
	}
	if count > 0 {
		return ErrDirectoryUserExists
	}
	if err := db.WithContext(ctx).Model(&model.Trunk{}).
		Where("domain = ? AND trunk_mode = ? AND register_user = ? AND name <> ?",
			trunk.Domain, string(TrunkModeRemoteRegister), trunk.RegisterUser, selfName).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check trunk user conflict %s/%s: %w", trunk.Domain, trunk.RegisterUser, err)
	}
	if count > 0 {
		return ErrDirectoryUserExists
	}
	return nil
}

// ListGateways returns enabled peer/register trunks for sofia.conf generation.
func (r *TrunkRepository) ListGateways(ctx context.Context) ([]Trunk, error) {
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).
		Where("trunk_mode IN ? AND enabled = ?", []string{string(TrunkModePeer), string(TrunkModeRegister)}, true).
		Order("profile, gateway_name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list trunk gateways: %w", err)
	}
	return trunksFromModels(rows), nil
}

func (r *TrunkRepository) ListAllTrunks(ctx context.Context) ([]Trunk, error) {
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).Order("domain, name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all trunks: %w", err)
	}
	return trunksFromModels(rows), nil
}

func trunkFromModel(row model.Trunk) Trunk {
	return Trunk{
		Domain:           row.Domain,
		Name:             row.Name,
		TrunkMode:        TrunkMode(row.TrunkMode),
		Profile:          row.Profile,
		GatewayName:      row.GatewayName,
		Proxy:            row.Proxy,
		Transport:        row.Transport,
		Username:         row.Username,
		Password:         row.Password,
		FromDomain:       row.FromDomain,
		FromUser:         row.FromUser,
		RegisterUser:     row.RegisterUser,
		RegisterPassword: row.RegisterPassword,
		CallerIDName:     row.CallerIDName,
		CallerIDNumber:   row.CallerIDNumber,
		ExpireSeconds:    row.ExpireSeconds,
		RetrySeconds:     row.RetrySeconds,
		CodecPrefs:       row.CodecPrefs,
		Enabled:          row.Enabled,
		Revision:         row.Revision,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
}

func trunksFromModels(rows []model.Trunk) []Trunk {
	result := make([]Trunk, 0, len(rows))
	for _, row := range rows {
		result = append(result, trunkFromModel(row))
	}
	return result
}

func newTrunkModel(trunk Trunk) model.Trunk {
	return model.Trunk{
		Domain:           trunk.Domain,
		Name:             trunk.Name,
		TrunkMode:        string(trunk.TrunkMode),
		Profile:          trunk.Profile,
		GatewayName:      trunk.GatewayName,
		Proxy:            trunk.Proxy,
		Transport:        trunk.Transport,
		Username:         trunk.Username,
		Password:         trunk.Password,
		FromDomain:       trunk.FromDomain,
		FromUser:         trunk.FromUser,
		RegisterUser:     trunk.RegisterUser,
		RegisterPassword: trunk.RegisterPassword,
		CallerIDName:     trunk.CallerIDName,
		CallerIDNumber:   trunk.CallerIDNumber,
		ExpireSeconds:    trunk.ExpireSeconds,
		RetrySeconds:     trunk.RetrySeconds,
		CodecPrefs:       trunk.CodecPrefs,
		Enabled:          trunk.Enabled,
		Revision:         1,
	}
}
