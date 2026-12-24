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

	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrFlowExists                = errors.New("flow already exists")
	ErrFlowVersionNotFound       = errors.New("flow version not found")
	ErrFlowVersionActionMismatch = errors.New("flow version action does not match the active version")
	ErrFlowInvalid               = errors.New("flow is invalid")
)

type FlowSummary struct {
	FlowID        string
	Name          string
	LatestVersion int
	ActiveVersion int
	UpdatedAt     time.Time
}

type FlowVersionInfo struct {
	Domain    string
	FlowID    string
	Name      string
	Version   int
	Active    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

type FlowVersion struct {
	FlowVersionInfo
	Definition ivr.FlowDef
}

// FlowRelease is the active revision pointer for one flow.
type FlowRelease struct {
	Domain        string
	FlowID        string
	ActiveVersion int
	Revision      uint64
	UpdatedAt     time.Time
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

// LoadFlow loads one concrete flow revision for a domain. A version of zero
// resolves the active release first; the returned definition always carries
// the concrete version so the manager can cache it immutably.
func (r *FlowRepository) LoadFlow(ctx context.Context, domain, flowID string, version int) (*ivr.FlowDef, error) {
	if flowID == "" {
		return nil, ivr.ErrFlowNotFound
	}
	domain = normalizeFlowDomain(domain)
	if version <= 0 {
		active, err := r.activeVersion(ctx, domain, flowID)
		if err != nil {
			return nil, err
		}
		version = active
	}
	flow, err := r.loadFlowRow(ctx, domain, flowID, version)
	if err != nil {
		return nil, err
	}
	return flow, nil
}

func (r *FlowRepository) loadFlowRow(ctx context.Context, domain, flowID string, version int) (*ivr.FlowDef, error) {
	query := r.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ?", domain, flowID)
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
	flow.Version = row.Version
	return &flow, nil
}

func (r *FlowRepository) activeVersion(ctx context.Context, domain, flowID string) (int, error) {
	version, ok, err := r.activeVersionExact(ctx, domain, flowID)
	if err != nil {
		return 0, err
	}
	if ok {
		return version, nil
	}
	return 0, ivr.ErrFlowNotFound
}

func (r *FlowRepository) activeVersionExact(ctx context.Context, domain, flowID string) (int, bool, error) {
	var row model.FlowRelease
	err := r.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ?", normalizeFlowDomain(domain), flowID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("load flow release %s/%s: %w", domain, flowID, err)
	}
	return row.ActiveVersion, true, nil
}

// LoadFlowVersion loads an exact version for the admin API. A version of 0
// means the active release. Explicit versions may be unpublished so operators
// can inspect history.
func (r *FlowRepository) LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*FlowVersion, error) {
	domain = normalizeFlowDomain(domain)
	if flowID == "" || version < 0 {
		return nil, ivr.ErrFlowNotFound
	}
	active, _, err := r.activeVersionExact(ctx, domain, flowID)
	if err != nil {
		return nil, err
	}
	if version == 0 {
		if active == 0 {
			return nil, ivr.ErrFlowNotFound
		}
		version = active
	}
	var row model.Flow
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ? AND version = ?", domain, flowID, version).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ivr.ErrFlowNotFound
		}
		return nil, fmt.Errorf("load flow %s/%s/%d: %w", domain, flowID, version, err)
	}
	item := FlowVersion{
		FlowVersionInfo: FlowVersionInfo{
			Domain:    row.Domain,
			FlowID:    row.FlowID,
			Name:      row.Name,
			Version:   row.Version,
			Active:    row.Version == active,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		},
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
		Select("flow_id", "name", "version", "updated_at").
		Where("domain = ?", domain).
		Order("flow_id, version DESC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flows %s: %w", domain, err)
	}
	active := make(map[string]int)
	releases, err := r.listFlowReleasesForDomain(ctx, domain)
	if err != nil {
		return nil, err
	}
	for _, release := range releases {
		active[release.FlowID] = release.ActiveVersion
	}
	byID := make(map[string]*FlowSummary)
	for _, row := range rows {
		summary := byID[row.FlowID]
		if summary == nil {
			summary = &FlowSummary{
				FlowID:        row.FlowID,
				Name:          row.Name,
				LatestVersion: row.Version,
				ActiveVersion: active[row.FlowID],
				UpdatedAt:     row.UpdatedAt,
			}
			byID[row.FlowID] = summary
		}
		if row.Version > summary.LatestVersion {
			summary.LatestVersion = row.Version
		}
		if row.UpdatedAt.After(summary.UpdatedAt) {
			summary.UpdatedAt = row.UpdatedAt
		}
	}
	result := make([]FlowSummary, 0, len(byID))
	for _, summary := range byID {
		result = append(result, *summary)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].FlowID < result[j].FlowID })
	return result, nil
}

type FlowListFilter struct {
	Domain string
	Query  string
	Limit  int
	Offset int
}

// ListFlowsPage returns one page of flow summaries ordered by flow_id. Each
// flow summary is still built from all of its versions so latest version,
// active release and updated_at stay consistent with ListFlows.
func (r *FlowRepository) ListFlowsPage(ctx context.Context, filter FlowListFilter) ([]FlowSummary, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	base := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.Flow{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("flow_id")+" OR "+likeClause("name")+")", pattern, pattern)
		}
		return query
	}
	var total int64
	if err := base().Distinct("flow_id").Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count flows %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var flowIDs []string
	if err := base().Distinct("flow_id").Order("flow_id ASC").Limit(limit).Offset(offset).Pluck("flow_id", &flowIDs).Error; err != nil {
		return nil, 0, fmt.Errorf("list flow ids %s: %w", domain, err)
	}
	if len(flowIDs) == 0 {
		return []FlowSummary{}, total, nil
	}
	var rows []model.Flow
	if err := r.db.WithContext(ctx).
		Select("flow_id", "name", "version", "updated_at").
		Where("domain = ? AND flow_id IN ?", domain, flowIDs).
		Order("flow_id, version DESC").
		Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list flows %s: %w", domain, err)
	}
	active := make(map[string]int)
	releases, err := r.listFlowReleasesForDomain(ctx, domain)
	if err != nil {
		return nil, 0, err
	}
	for _, release := range releases {
		active[release.FlowID] = release.ActiveVersion
	}
	byID := make(map[string]*FlowSummary, len(flowIDs))
	for _, row := range rows {
		summary := byID[row.FlowID]
		if summary == nil {
			summary = &FlowSummary{
				FlowID:        row.FlowID,
				Name:          row.Name,
				LatestVersion: row.Version,
				ActiveVersion: active[row.FlowID],
				UpdatedAt:     row.UpdatedAt,
			}
			byID[row.FlowID] = summary
		}
		if row.Version > summary.LatestVersion {
			summary.LatestVersion = row.Version
		}
		if row.UpdatedAt.After(summary.UpdatedAt) {
			summary.UpdatedAt = row.UpdatedAt
		}
	}
	result := make([]FlowSummary, 0, len(flowIDs))
	for _, flowID := range flowIDs {
		if summary := byID[flowID]; summary != nil {
			result = append(result, *summary)
		}
	}
	return result, total, nil
}

func (r *FlowRepository) ListFlowVersionsPage(ctx context.Context, domain, flowID string, limit, offset int) ([]FlowVersionInfo, int64, error) {
	domain = normalizeFlowDomain(domain)
	if flowID == "" {
		return nil, 0, ivr.ErrFlowNotFound
	}
	var total int64
	if err := r.db.WithContext(ctx).Model(&model.Flow{}).
		Where("domain = ? AND flow_id = ?", domain, flowID).
		Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count flow versions %s/%s: %w", domain, flowID, err)
	}
	if total == 0 {
		return nil, 0, ivr.ErrFlowNotFound
	}
	limit, offset = NormalizePage(limit, offset)
	var rows []model.Flow
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ?", domain, flowID).
		Order("version DESC").
		Limit(limit).Offset(offset).
		Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list flow versions %s/%s: %w", domain, flowID, err)
	}
	active, _, err := r.activeVersionExact(ctx, domain, flowID)
	if err != nil {
		return nil, 0, err
	}
	result := make([]FlowVersionInfo, 0, len(rows))
	for _, row := range rows {
		result = append(result, FlowVersionInfo{
			Domain:    row.Domain,
			FlowID:    row.FlowID,
			Name:      row.Name,
			Version:   row.Version,
			Active:    row.Version == active,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	return result, total, nil
}

func (r *FlowRepository) listFlowReleasesForDomain(ctx context.Context, domain string) ([]FlowRelease, error) {
	var rows []model.FlowRelease
	if err := r.db.WithContext(ctx).
		Where("domain = ?", normalizeFlowDomain(domain)).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow releases %s: %w", domain, err)
	}
	result := make([]FlowRelease, 0, len(rows))
	for _, row := range rows {
		result = append(result, FlowRelease{
			Domain: row.Domain, FlowID: row.FlowID, ActiveVersion: row.ActiveVersion,
			Revision: row.Revision, UpdatedAt: row.UpdatedAt,
		})
	}
	return result, nil
}

// ListFlowReleases returns every active release pointer for the config
// snapshot. It is called inside the snapshot read transaction.
func (r *FlowRepository) ListFlowReleases(ctx context.Context) ([]FlowRelease, error) {
	var rows []model.FlowRelease
	if err := r.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow releases: %w", err)
	}
	result := make([]FlowRelease, 0, len(rows))
	for _, row := range rows {
		result = append(result, FlowRelease{
			Domain: row.Domain, FlowID: row.FlowID, ActiveVersion: row.ActiveVersion,
			Revision: row.Revision, UpdatedAt: row.UpdatedAt,
		})
	}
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
	active, _, err := r.activeVersionExact(ctx, domain, flowID)
	if err != nil {
		return nil, err
	}
	result := make([]FlowVersionInfo, 0, len(rows))
	for _, row := range rows {
		result = append(result, FlowVersionInfo{
			Domain:    row.Domain,
			FlowID:    row.FlowID,
			Name:      row.Name,
			Version:   row.Version,
			Active:    row.Version == active,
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
	now := time.Now()
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.Flow{
			Domain:     domain,
			FlowID:     flow.ID,
			Name:       flow.Name,
			Version:    flow.Version,
			Definition: string(definition),
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateKey(err) {
				return ErrFlowExists
			}
			if mapped := classifyDomainError(ctx, tx, domain, err); mapped != nil {
				return mapped
			}
			return fmt.Errorf("create flow %s/%s: %w", domain, flow.ID, err)
		}
		release := model.FlowRelease{
			Domain:        domain,
			FlowID:        flow.ID,
			ActiveVersion: flow.Version,
			Revision:      1,
			UpdatedAt:     now,
		}
		if err := tx.Create(&release).Error; err != nil {
			return fmt.Errorf("create flow release %s/%s: %w", domain, flow.ID, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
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
			now := time.Now()
			row := model.Flow{
				Domain:     domain,
				FlowID:     flowID,
				Name:       flow.Name,
				Version:    flow.Version,
				Definition: string(definition),
				CreatedAt:  now,
				UpdatedAt:  now,
			}
			if err := tx.Create(&row).Error; err != nil {
				if mapped := classifyDomainError(ctx, tx, domain, err); mapped != nil {
					return mapped
				}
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

// PublishFlowVersion moves the active release pointer to version. Publishing
// an older version is the rollback path; revisions are immutable.
func (r *FlowRepository) PublishFlowVersion(ctx context.Context, domain, flowID string, version int) error {
	domain = normalizeFlowDomain(domain)
	if flowID == "" || version <= 0 {
		return ErrFlowVersionNotFound
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.Flow{}).
			Where("domain = ? AND flow_id = ? AND version = ?", domain, flowID, version).
			Count(&count).Error; err != nil {
			return fmt.Errorf("check flow %s/%s/%d: %w", domain, flowID, version, err)
		}
		if count == 0 {
			return ErrFlowVersionNotFound
		}
		return upsertFlowRelease(tx, domain, flowID, version)
	})
}

// PublishFlowVersionChecked enforces the direction of the release pointer
// change in addition to activating an existing version. A rollback must target
// a strictly older version; a publish must not move the pointer backwards.
func (r *FlowRepository) PublishFlowVersionChecked(ctx context.Context, domain, flowID string, version int, rollback bool) error {
	domain = normalizeFlowDomain(domain)
	if flowID == "" || version <= 0 {
		return ErrFlowVersionNotFound
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.Flow{}).
			Where("domain = ? AND flow_id = ? AND version = ?", domain, flowID, version).
			Count(&count).Error; err != nil {
			return fmt.Errorf("check flow %s/%s/%d: %w", domain, flowID, version, err)
		}
		if count == 0 {
			return ErrFlowVersionNotFound
		}
		var release model.FlowRelease
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("domain = ? AND flow_id = ?", domain, flowID).
			First(&release).Error
		active := 0
		if err == nil {
			active = release.ActiveVersion
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("load flow release %s/%s: %w", domain, flowID, err)
		}
		if rollback {
			if active == 0 || version >= active {
				return ErrFlowVersionActionMismatch
			}
		} else if active > 0 && version < active {
			return ErrFlowVersionActionMismatch
		}
		return upsertFlowRelease(tx, domain, flowID, version)
	})
}

func upsertFlowRelease(tx *gorm.DB, domain, flowID string, version int) error {
	now := time.Now()
	release := model.FlowRelease{
		Domain:        domain,
		FlowID:        flowID,
		ActiveVersion: version,
		Revision:      1,
		UpdatedAt:     now,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "domain"}, {Name: "flow_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"active_version": version,
			"revision":       gorm.Expr("revision + 1"),
			"updated_at":     now,
		}),
	}).Create(&release).Error; err != nil {
		return fmt.Errorf("publish flow %s/%s/%d: %w", domain, flowID, version, err)
	}
	return nil
}

func normalizeFlowDomain(domain string) string {
	return tenantdomain.Normalize(domain)
}
