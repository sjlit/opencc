package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrInboundRouteNotFound = errors.New("inbound route not found")
	ErrInboundRouteExists   = errors.New("inbound route already exists")
)

type InboundRoute struct {
	Domain      string
	Destination string
	FlowID      string
	FlowVersion int
	Enabled     bool
	Revision    uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type InboundRouteRepository struct {
	db *gorm.DB
}

func (s *Store) InboundRoutes() *InboundRouteRepository {
	return &InboundRouteRepository{db: s.db}
}

// LookupInbound is used by the /fs/xml entry provider. A destination with no
// configured route is not an error; the dialplan falls back to the default
// flow.
func (r *InboundRouteRepository) LookupInbound(ctx context.Context, domain, destination string) (string, int, bool, error) {
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return "", 0, false, nil
	}
	var row model.InboundRoute
	err := r.db.WithContext(ctx).
		Where("domain = ? AND destination = ? AND enabled = ?", domain, destination, true).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", 0, false, nil
		}
		return "", 0, false, fmt.Errorf("lookup inbound route %s/%s: %w", domain, destination, err)
	}
	return row.FlowID, intValue(row.FlowVersion), true, nil
}

func (r *InboundRouteRepository) ListInboundRoutes(ctx context.Context, domain string) ([]InboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.InboundRoute
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("destination").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list inbound routes %s: %w", domain, err)
	}
	return inboundRoutesFromModels(rows), nil
}

type InboundRouteListFilter struct {
	Domain  string
	Query   string
	FlowID  string
	Enabled *bool
	Limit   int
	Offset  int
}

func (r *InboundRouteRepository) ListInboundRoutesPage(ctx context.Context, filter InboundRouteListFilter) ([]InboundRoute, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.InboundRoute{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("destination")+" OR "+likeClause("flow_id")+")", pattern, pattern)
		}
		if flowID := strings.TrimSpace(filter.FlowID); flowID != "" {
			query = query.Where("flow_id = ?", flowID)
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count inbound routes %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.InboundRoute
	if err := build().Order("destination ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list inbound routes %s: %w", domain, err)
	}
	return inboundRoutesFromModels(rows), total, nil
}

func (r *InboundRouteRepository) GetInboundRoute(ctx context.Context, domain, destination string) (*InboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return nil, ErrInboundRouteNotFound
	}
	var row model.InboundRoute
	err := r.db.WithContext(ctx).
		Where("domain = ? AND destination = ?", domain, destination).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInboundRouteNotFound
		}
		return nil, fmt.Errorf("get inbound route %s/%s: %w", domain, destination, err)
	}
	route := inboundRouteFromModel(row)
	return &route, nil
}

func (r *InboundRouteRepository) CreateInboundRoute(ctx context.Context, route InboundRoute) error {
	route.Domain = normalizeFlowDomain(route.Domain)
	route.Destination = strings.TrimSpace(route.Destination)
	route.FlowID = strings.TrimSpace(route.FlowID)
	row := newInboundRouteModel(route)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return ErrInboundRouteExists
		}
		if mapped := classifyDomainError(ctx, r.db, route.Domain, err); mapped != nil {
			return mapped
		}
		return fmt.Errorf("create inbound route %s/%s: %w", route.Domain, route.Destination, err)
	}
	return nil
}

func (r *InboundRouteRepository) UpdateInboundRoute(ctx context.Context, route InboundRoute) error {
	route.Domain = normalizeFlowDomain(route.Domain)
	route.Destination = strings.TrimSpace(route.Destination)
	route.FlowID = strings.TrimSpace(route.FlowID)
	query := r.db.WithContext(ctx).Model(&model.InboundRoute{}).
		Where("domain = ? AND destination = ?", route.Domain, route.Destination)
	if route.Revision > 0 {
		query = query.Where("revision = ?", route.Revision)
	}
	result := query.Updates(map[string]any{
		"flow_id":      route.FlowID,
		"flow_version": nullableIntValue(route.FlowVersion),
		"enabled":      route.Enabled,
		"revision":     gorm.Expr("revision + 1"),
	})
	if result.Error != nil {
		if mapped := classifyDomainError(ctx, r.db, route.Domain, result.Error); mapped != nil {
			return mapped
		}
		return fmt.Errorf("update inbound route %s/%s: %w", route.Domain, route.Destination, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var row model.InboundRoute
	if err := r.db.WithContext(ctx).Select("revision").
		Where("domain = ? AND destination = ?", route.Domain, route.Destination).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInboundRouteNotFound
		}
		return fmt.Errorf("check inbound route %s/%s: %w", route.Domain, route.Destination, err)
	}
	if route.Revision > 0 {
		return ErrRevisionConflict
	}
	return nil
}

func (r *InboundRouteRepository) DeleteInboundRoute(ctx context.Context, domain, destination string) error {
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	result := r.db.WithContext(ctx).
		Where("domain = ? AND destination = ?", domain, destination).
		Delete(&model.InboundRoute{})
	if result.Error != nil {
		return fmt.Errorf("delete inbound route %s/%s: %w", domain, destination, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrInboundRouteNotFound
	}
	return nil
}

func (r *InboundRouteRepository) ListAllInboundRoutes(ctx context.Context) ([]InboundRoute, error) {
	var rows []model.InboundRoute
	if err := r.db.WithContext(ctx).Order("domain, destination").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all inbound routes: %w", err)
	}
	return inboundRoutesFromModels(rows), nil
}

func inboundRouteFromModel(row model.InboundRoute) InboundRoute {
	return InboundRoute{
		Domain:      row.Domain,
		Destination: row.Destination,
		FlowID:      row.FlowID,
		FlowVersion: intValue(row.FlowVersion),
		Enabled:     row.Enabled,
		Revision:    row.Revision,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}
}

func inboundRoutesFromModels(rows []model.InboundRoute) []InboundRoute {
	result := make([]InboundRoute, 0, len(rows))
	for _, row := range rows {
		result = append(result, inboundRouteFromModel(row))
	}
	return result
}

func newInboundRouteModel(route InboundRoute) model.InboundRoute {
	return model.InboundRoute{
		Domain:      route.Domain,
		Destination: route.Destination,
		FlowID:      route.FlowID,
		FlowVersion: intPointer(route.FlowVersion),
		Enabled:     route.Enabled,
		Revision:    1,
	}
}
