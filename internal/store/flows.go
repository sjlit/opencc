package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrFlowExists          = errors.New("flow already exists")
	ErrFlowVersionNotFound = errors.New("flow version not found")
	ErrFlowInvalid         = errors.New("flow is invalid")
)

type FlowSummary struct {
	FlowID        string
	Name          string
	LatestVersion int
	ActiveVersion int
	LatestEnabled bool
	UpdatedAt     time.Time
}

type FlowVersionInfo struct {
	Domain    string
	FlowID    string
	Name      string
	Version   int
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

type FlowVersion struct {
	FlowVersionInfo
	Definition ivr.FlowDef
}

type FlowRepository struct {
	db *gorm.DB
}

func (s *Store) Flows() *FlowRepository {
	return &FlowRepository{db: s.db}
}

// checkFlow rejects a definition that does not compile. It is the same check
// the runtime applies when it loads a flow.
func checkFlow(def *ivr.FlowDef) error {
	if _, lint := ivr.Compile(def); !lint.Valid() {
		return fmt.Errorf("%w: %v", ErrFlowInvalid, &ivr.ValidationError{Issues: lint.Errors})
	}
	return nil
}

// LoadFlow loads one enabled flow version for a domain. When a
// domain-specific default flow does not exist, it falls back to the default
// domain so every domain can share the seeded flow without duplicating rows.
// Non-default flow IDs never cross domains.
func (r *FlowRepository) LoadFlow(ctx context.Context, domain, flowID string, version int) (*ivr.FlowDef, error) {
	if flowID == "" {
		return nil, ivr.ErrFlowNotFound
	}
	domain = normalizeFlowDomain(domain)
	flow, err := r.loadFlowRow(ctx, domain, flowID, version)
	if errors.Is(err, ivr.ErrFlowNotFound) && flowID == "default" && domain != "default" {
		flow, err = r.loadFlowRow(ctx, "default", flowID, version)
	}
	if err != nil {
		return nil, err
	}
	return flow, nil
}

func (r *FlowRepository) loadFlowRow(ctx context.Context, domain, flowID string, version int) (*ivr.FlowDef, error) {
	query := r.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ? AND enabled = ?", domain, flowID, true)
	if version > 0 {
		query = query.Where("version = ?", version)
	}
	var row model.Flow
	if err := query.Order("version DESC").First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ivr.ErrFlowNotFound
		}
		return nil, fmt.Errorf("load flow %s/%s: %w", domain, flowID, err)
	}
	var flow ivr.FlowDef
	if err := json.Unmarshal([]byte(row.Definition), &flow); err != nil {
		return nil, fmt.Errorf("decode flow %s/%s: %w", domain, flowID, err)
	}
	if flow.Domain == "" {
		flow.Domain = domain
	}
	if flow.ID == "" {
		flow.ID = flowID
	}
	// The database row is authoritative; a definition may omit version.
	flow.Version = row.Version
	return &flow, nil
}

// LoadFlowVersion loads an exact version for the admin API. A version of 0
// means the latest enabled version. Explicit versions may be disabled so
// operators can inspect history.
func (r *FlowRepository) LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*FlowVersion, error) {
	domain = normalizeFlowDomain(domain)
	if flowID == "" || version < 0 {
		return nil, ivr.ErrFlowNotFound
	}
	query := r.db.WithContext(ctx).Where("domain = ? AND flow_id = ?", domain, flowID)
	if version == 0 {
		query = query.Where("enabled = ?", true).Order("version DESC")
	} else {
		query = query.Where("version = ?", version).Order("version DESC")
	}
	var row model.Flow
	if err := query.First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ivr.ErrFlowNotFound
		}
		return nil, fmt.Errorf("load flow %s/%s/%d: %w", domain, flowID, version, err)
	}
	item := FlowVersion{
		Domain:    row.Domain,
		FlowID:    row.FlowID,
		Name:      row.Name,
		Version:   row.Version,
		Enabled:   row.Enabled,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
	if err := json.Unmarshal([]byte(row.Definition), &item.Definition); err != nil {
		return nil, fmt.Errorf("decode flow %s/%s/%d: %w", domain, flowID, version, err)
	}
	item.Definition.Domain = item.Domain
	item.Definition.ID = item.FlowID
	item.Definition.Version = item.Version
	if item.Definition.Name == "" {
		item.Definition.Name = item.Name
	}
	return &item, nil
}

func (r *FlowRepository) ListFlows(ctx context.Context, domain string) ([]FlowSummary, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Flow
	if err := r.db.WithContext(ctx).
		Select("flow_id", "name", "version", "enabled", "updated_at").
		Where("domain = ?", domain).
		Order("flow_id, version DESC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flows %s: %w", domain, err)
	}

	byID := make(map[string]*FlowSummary)
	for _, row := range rows {
		summary := byID[row.FlowID]
		if summary == nil {
			summary = &FlowSummary{
				FlowID:        row.FlowID,
				Name:          row.Name,
				LatestVersion: row.Version,
				LatestEnabled: row.Enabled,
				UpdatedAt:     row.UpdatedAt,
			}
			byID[row.FlowID] = summary
		}
		if row.Enabled && row.Version > summary.ActiveVersion {
			summary.ActiveVersion = row.Version
		}
	}
	result := make([]FlowSummary, 0, len(byID))
	for _, summary := range byID {
		result = append(result, *summary)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].FlowID < result[j].FlowID })
	return result, nil
}

func (r *FlowRepository) ListFlowVersions(ctx context.Context, domain, flowID string) ([]FlowVersionInfo, error) {
	domain = normalizeFlowDomain(domain)
	if flowID == "" {
		return nil, ivr.ErrFlowNotFound
	}
	var rows []model.Flow
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ?", domain, flowID).
		Order("version DESC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow versions %s/%s: %w", domain, flowID, err)
	}
	if len(rows) == 0 {
		return nil, ivr.ErrFlowNotFound
	}
	result := make([]FlowVersionInfo, 0, len(rows))
	for _, row := range rows {
		result = append(result, FlowVersionInfo{
			Domain:    row.Domain,
			FlowID:    row.FlowID,
			Name:      row.Name,
			Version:   row.Version,
			Enabled:   row.Enabled,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	return result, nil
}

func (r *FlowRepository) CreateFlow(ctx context.Context, domain string, flow ivr.FlowDef) (*FlowVersion, error) {
	domain = normalizeFlowDomain(domain)
	flow.Domain = domain
	flow.Version = 1
	if flow.ID == "" {
		return nil, fmt.Errorf("%w: flow id is required", ErrFlowInvalid)
	}
	if err := checkFlow(&flow); err != nil {
		return nil, err
	}
	definition, err := json.Marshal(flow)
	if err != nil {
		return nil, fmt.Errorf("encode flow %s/%s: %w", domain, flow.ID, err)
	}
	row := model.Flow{
		Domain:     domain,
		FlowID:     flow.ID,
		Name:       flow.Name,
		Version:    flow.Version,
		Definition: string(definition),
		Enabled:    true,
	}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return nil, ErrFlowExists
		}
		return nil, fmt.Errorf("create flow %s/%s: %w", domain, flow.ID, err)
	}
	return r.LoadFlowVersion(ctx, domain, flow.ID, flow.Version)
}

func (r *FlowRepository) CreateFlowVersion(ctx context.Context, domain, flowID string, flow ivr.FlowDef) (*FlowVersion, error) {
	domain = normalizeFlowDomain(domain)
	if flowID == "" {
		return nil, ivr.ErrFlowNotFound
	}
	var lastErr error
	for range 3 {
		createdVersion := 0
		err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var latest model.Flow
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("version", "name").
				Where("domain = ? AND flow_id = ?", domain, flowID).
				Order("version DESC").
				First(&latest).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ivr.ErrFlowNotFound
				}
				return fmt.Errorf("load latest flow %s/%s: %w", domain, flowID, err)
			}
			flow.Domain = domain
			flow.ID = flowID
			flow.Version = latest.Version + 1
			if flow.Name == "" {
				flow.Name = latest.Name
			}
			if err := checkFlow(&flow); err != nil {
				return err
			}
			definition, err := json.Marshal(flow)
			if err != nil {
				return fmt.Errorf("encode flow %s/%s/%d: %w", domain, flowID, flow.Version, err)
			}
			row := model.Flow{
				Domain:     domain,
				FlowID:     flowID,
				Name:       flow.Name,
				Version:    flow.Version,
				Definition: string(definition),
				Enabled:    true,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			createdVersion = flow.Version
			return nil
		})
		if err == nil {
			return r.LoadFlowVersion(ctx, domain, flowID, createdVersion)
		}
		if isDuplicateKey(err) {
			lastErr = err
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("create flow version %s/%s: %w", domain, flowID, lastErr)
}

func (r *FlowRepository) SetFlowVersionEnabled(ctx context.Context, domain, flowID string, version int, enabled bool) error {
	domain = normalizeFlowDomain(domain)
	if flowID == "" || version <= 0 {
		return ErrFlowVersionNotFound
	}
	result := r.db.WithContext(ctx).Model(&model.Flow{}).
		Where("domain = ? AND flow_id = ? AND version = ?", domain, flowID, version).
		Update("enabled", enabled)
	if result.Error != nil {
		return fmt.Errorf("set flow %s/%s/%d enabled: %w", domain, flowID, version, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.Flow{}).
		Where("domain = ? AND flow_id = ? AND version = ?", domain, flowID, version).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check flow %s/%s/%d: %w", domain, flowID, version, err)
	}
	if count == 0 {
		return ErrFlowVersionNotFound
	}
	return nil
}

func (r *FlowRepository) DeleteFlowVersion(ctx context.Context, domain, flowID string, version int) error {
	return r.SetFlowVersionEnabled(ctx, domain, flowID, version, false)
}

func normalizeFlowDomain(domain string) string {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		return "default"
	}
	return domain
}
