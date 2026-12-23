package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrOutboundRouteNotFound = errors.New("outbound route not found")
	ErrOutboundRouteExists   = errors.New("outbound route already exists")
	ErrOutboundRouteInvalid  = errors.New("outbound route is invalid")
)

var (
	outboundPrefixPattern = regexp.MustCompile(`^[0-9+]{1,32}$`)
	outboundNamePattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

type OutboundRoute struct {
	Domain         string
	Name           string
	Priority       int
	MatchPrefix    string
	StripDigits    int
	Prepend        string
	TrunkName      string
	CallerIDMode   string
	CallerIDNumber string
	Enabled        bool
	Revision       uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type OutboundRouteRepository struct {
	db *gorm.DB
}

func (s *Store) OutboundRoutes() *OutboundRouteRepository {
	return &OutboundRouteRepository{db: s.db}
}

func NormalizeOutboundRoute(route *OutboundRoute) error {
	if route == nil {
		return fmt.Errorf("%w: nil route", ErrOutboundRouteInvalid)
	}
	route.Domain = normalizeFlowDomain(route.Domain)
	route.Name = strings.TrimSpace(route.Name)
	route.MatchPrefix = strings.TrimSpace(route.MatchPrefix)
	route.Prepend = strings.TrimSpace(route.Prepend)
	route.TrunkName = strings.TrimSpace(route.TrunkName)
	route.CallerIDMode = strings.ToLower(strings.TrimSpace(route.CallerIDMode))
	route.CallerIDNumber = strings.TrimSpace(route.CallerIDNumber)
	if route.CallerIDMode == "" {
		route.CallerIDMode = "trunk"
	}
	switch route.CallerIDMode {
	case "trunk", "device", "custom":
	default:
		return fmt.Errorf("%w: caller_id_mode must be trunk/device/custom", ErrOutboundRouteInvalid)
	}
	if !outboundNamePattern.MatchString(route.Name) {
		return fmt.Errorf("%w: invalid route name", ErrOutboundRouteInvalid)
	}
	if !outboundPrefixPattern.MatchString(route.MatchPrefix) {
		return fmt.Errorf("%w: match_prefix must be digits or +", ErrOutboundRouteInvalid)
	}
	if route.Priority < 0 || route.Priority > 1000 {
		return fmt.Errorf("%w: priority out of range", ErrOutboundRouteInvalid)
	}
	if route.StripDigits < 0 || route.StripDigits > len(route.MatchPrefix) {
		return fmt.Errorf("%w: strip_digits out of range", ErrOutboundRouteInvalid)
	}
	if route.Prepend != "" && !outboundPrefixPattern.MatchString(route.Prepend) {
		return fmt.Errorf("%w: prepend must be digits or +", ErrOutboundRouteInvalid)
	}
	if route.TrunkName == "" {
		return fmt.Errorf("%w: trunk_name is required", ErrOutboundRouteInvalid)
	}
	if route.CallerIDMode == "custom" && route.CallerIDNumber == "" {
		return fmt.Errorf("%w: caller_id_number is required for custom mode", ErrOutboundRouteInvalid)
	}
	return nil
}

func (r *OutboundRouteRepository) GetOutboundRoute(ctx context.Context, domain, name string) (*OutboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrOutboundRouteNotFound
	}
	var row model.OutboundRoute
	err := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrOutboundRouteNotFound
		}
		return nil, fmt.Errorf("get outbound route %s/%s: %w", domain, name, err)
	}
	route := outboundRouteFromModel(row)
	return &route, nil
}

func (r *OutboundRouteRepository) ListOutboundRoutes(ctx context.Context, domain string) ([]OutboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.OutboundRoute
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("priority, name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list outbound routes %s: %w", domain, err)
	}
	return outboundRoutesFromModels(rows), nil
}

type OutboundRouteListFilter struct {
	Domain    string
	Query     string
	TrunkName string
	Enabled   *bool
	Limit     int
	Offset    int
}

func (r *OutboundRouteRepository) ListOutboundRoutesPage(ctx context.Context, filter OutboundRouteListFilter) ([]OutboundRoute, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.OutboundRoute{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("name")+" OR "+likeClause("match_prefix")+" OR "+likeClause("trunk_name")+")", pattern, pattern, pattern)
		}
		if trunkName := strings.TrimSpace(filter.TrunkName); trunkName != "" {
			query = query.Where("trunk_name = ?", trunkName)
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count outbound routes %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.OutboundRoute
	if err := build().Order("priority ASC, name ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list outbound routes %s: %w", domain, err)
	}
	return outboundRoutesFromModels(rows), total, nil
}

// LookupOutbound returns the best enabled route and its trunk for a dialed
// number. The caller must ensure the trunk is enabled; a disabled trunk makes
// the route unavailable rather than silently falling through to another.
func (r *OutboundRouteRepository) LookupOutbound(ctx context.Context, domain, destination string) (*OutboundRoute, *Trunk, error) {
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	routes, err := r.ListOutboundRoutes(ctx, domain)
	if err != nil {
		return nil, nil, err
	}
	var best *OutboundRoute
	for i := range routes {
		route := &routes[i]
		if !route.Enabled || !strings.HasPrefix(destination, route.MatchPrefix) {
			continue
		}
		if best == nil || len(route.MatchPrefix) > len(best.MatchPrefix) ||
			(len(route.MatchPrefix) == len(best.MatchPrefix) && route.Priority < best.Priority) {
			best = route
		}
	}
	if best == nil {
		return nil, nil, ErrOutboundRouteNotFound
	}
	trunk, err := r.trunkForRoute(ctx, best)
	if err != nil {
		return nil, nil, err
	}
	return best, trunk, nil
}

func (r *OutboundRouteRepository) trunkForRoute(ctx context.Context, route *OutboundRoute) (*Trunk, error) {
	trunk, err := (&TrunkRepository{db: r.db}).GetTrunk(ctx, route.Domain, route.TrunkName)
	if err != nil {
		return nil, err
	}
	if !trunk.Enabled {
		return nil, ErrTrunkNotFound
	}
	return trunk, nil
}

func (r *OutboundRouteRepository) CreateOutboundRoute(ctx context.Context, route OutboundRoute) error {
	if err := NormalizeOutboundRoute(&route); err != nil {
		return err
	}
	if err := r.ensureTrunk(ctx, route); err != nil {
		return err
	}
	row := newOutboundRouteModel(route)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return ErrOutboundRouteExists
		}
		if mapped := classifyDomainError(ctx, r.db, route.Domain, err); mapped != nil {
			return mapped
		}
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: %w", ErrTrunkNotFound, err)
		}
		return fmt.Errorf("create outbound route %s/%s: %w", route.Domain, route.Name, err)
	}
	return nil
}

func (r *OutboundRouteRepository) UpdateOutboundRoute(ctx context.Context, route OutboundRoute) error {
	if err := NormalizeOutboundRoute(&route); err != nil {
		return err
	}
	if err := r.ensureTrunk(ctx, route); err != nil {
		return err
	}
	query := r.db.WithContext(ctx).Model(&model.OutboundRoute{}).
		Where("domain = ? AND name = ?", route.Domain, route.Name)
	if route.Revision > 0 {
		query = query.Where("revision = ?", route.Revision)
	}
	result := query.Updates(map[string]any{
		"priority":         route.Priority,
		"match_prefix":     route.MatchPrefix,
		"strip_digits":     route.StripDigits,
		"prepend":          route.Prepend,
		"trunk_name":       route.TrunkName,
		"caller_id_mode":   route.CallerIDMode,
		"caller_id_number": route.CallerIDNumber,
		"enabled":          route.Enabled,
		"revision":         gorm.Expr("revision + 1"),
	})
	if result.Error != nil {
		if mapped := classifyDomainError(ctx, r.db, route.Domain, result.Error); mapped != nil {
			return mapped
		}
		if isForeignKeyViolation(result.Error) {
			return fmt.Errorf("%w: %w", ErrTrunkNotFound, result.Error)
		}
		return fmt.Errorf("update outbound route %s/%s: %w", route.Domain, route.Name, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var row model.OutboundRoute
	if err := r.db.WithContext(ctx).Select("revision").
		Where("domain = ? AND name = ?", route.Domain, route.Name).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOutboundRouteNotFound
		}
		return fmt.Errorf("check outbound route %s/%s: %w", route.Domain, route.Name, err)
	}
	if route.Revision > 0 {
		return ErrRevisionConflict
	}
	return nil
}

func (r *OutboundRouteRepository) DeleteOutboundRoute(ctx context.Context, domain, name string) error {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	result := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		Delete(&model.OutboundRoute{})
	if result.Error != nil {
		return fmt.Errorf("delete outbound route %s/%s: %w", domain, name, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrOutboundRouteNotFound
	}
	return nil
}

func (r *OutboundRouteRepository) ensureTrunk(ctx context.Context, route OutboundRoute) error {
	exists, err := domainExists(ctx, r.db, route.Domain)
	if err != nil {
		return fmt.Errorf("check outbound route domain %s: %w", route.Domain, err)
	}
	if !exists {
		return ErrDomainNotFound
	}
	trunk, err := (&TrunkRepository{db: r.db}).GetTrunk(ctx, route.Domain, route.TrunkName)
	if err != nil {
		return err
	}
	if !trunk.Enabled {
		return fmt.Errorf("%w: trunk %q is disabled", ErrOutboundRouteInvalid, route.TrunkName)
	}
	return nil
}

func (r *OutboundRouteRepository) ListAllOutboundRoutes(ctx context.Context) ([]OutboundRoute, error) {
	var rows []model.OutboundRoute
	if err := r.db.WithContext(ctx).Order("domain, priority, name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all outbound routes: %w", err)
	}
	return outboundRoutesFromModels(rows), nil
}

func outboundRouteFromModel(row model.OutboundRoute) OutboundRoute {
	return OutboundRoute{
		Domain:         row.Domain,
		Name:           row.Name,
		Priority:       row.Priority,
		MatchPrefix:    row.MatchPrefix,
		StripDigits:    row.StripDigits,
		Prepend:        row.Prepend,
		TrunkName:      row.TrunkName,
		CallerIDMode:   row.CallerIDMode,
		CallerIDNumber: row.CallerIDNumber,
		Enabled:        row.Enabled,
		Revision:       row.Revision,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

func outboundRoutesFromModels(rows []model.OutboundRoute) []OutboundRoute {
	result := make([]OutboundRoute, 0, len(rows))
	for _, row := range rows {
		result = append(result, outboundRouteFromModel(row))
	}
	return result
}

func newOutboundRouteModel(route OutboundRoute) model.OutboundRoute {
	return model.OutboundRoute{
		Domain:         route.Domain,
		Name:           route.Name,
		Priority:       route.Priority,
		MatchPrefix:    route.MatchPrefix,
		StripDigits:    route.StripDigits,
		Prepend:        route.Prepend,
		TrunkName:      route.TrunkName,
		CallerIDMode:   route.CallerIDMode,
		CallerIDNumber: route.CallerIDNumber,
		Enabled:        route.Enabled,
		Revision:       1,
	}
}
