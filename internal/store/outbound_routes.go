package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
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
	Version        uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type OutboundRouteRepository struct {
	db *sql.DB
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
	case "trunk", "extension", "custom":
	default:
		return fmt.Errorf("%w: caller_id_mode must be trunk/extension/custom", ErrOutboundRouteInvalid)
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
	route, err := scanOutboundRoute(r.db.QueryRowContext(ctx, outboundSelect+`
WHERE domain = ? AND name = ?
LIMIT 1`, domain, name))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrOutboundRouteNotFound
		}
		return nil, fmt.Errorf("get outbound route %s/%s: %w", domain, name, err)
	}
	return route, nil
}

const outboundSelect = `
SELECT domain, name, priority, match_prefix, strip_digits, prepend, trunk_name,
       caller_id_mode, caller_id_number, enabled, version, created_at, updated_at
FROM outbound_routes`

func (r *OutboundRouteRepository) ListOutboundRoutes(ctx context.Context, domain string) ([]OutboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	rows, err := r.db.QueryContext(ctx, outboundSelect+`
WHERE domain = ?
ORDER BY priority, name`, domain)
	if err != nil {
		return nil, fmt.Errorf("list outbound routes %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]OutboundRoute, 0)
	for rows.Next() {
		route, err := scanOutboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan outbound route %s: %w", domain, err)
		}
		result = append(result, *route)
	}
	return result, rows.Err()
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
	_, err := r.db.ExecContext(ctx, `
INSERT INTO outbound_routes
(domain, name, priority, match_prefix, strip_digits, prepend, trunk_name,
 caller_id_mode, caller_id_number, enabled)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		route.Domain, route.Name, route.Priority, route.MatchPrefix, route.StripDigits,
		route.Prepend, route.TrunkName, route.CallerIDMode, route.CallerIDNumber,
		boolInt(route.Enabled))
	if err != nil {
		if isDuplicateKey(err) {
			return ErrOutboundRouteExists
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
	query := `
UPDATE outbound_routes
SET priority = ?, match_prefix = ?, strip_digits = ?, prepend = ?, trunk_name = ?,
    caller_id_mode = ?, caller_id_number = ?, enabled = ?, version = version + 1
WHERE domain = ? AND name = ?`
	args := []any{
		route.Priority, route.MatchPrefix, route.StripDigits, route.Prepend, route.TrunkName,
		route.CallerIDMode, route.CallerIDNumber, boolInt(route.Enabled),
		route.Domain, route.Name,
	}
	if route.Version > 0 {
		query += " AND version = ?"
		args = append(args, route.Version)
	}
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("update outbound route %s/%s: %w", route.Domain, route.Name, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows > 0 {
		return nil
	}
	var current uint64
	if err := r.db.QueryRowContext(ctx, `
SELECT version FROM outbound_routes WHERE domain = ? AND name = ? LIMIT 1`,
		route.Domain, route.Name).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOutboundRouteNotFound
		}
		return fmt.Errorf("check outbound route %s/%s: %w", route.Domain, route.Name, err)
	}
	if route.Version > 0 {
		return ErrVersionConflict
	}
	return nil
}

func (r *OutboundRouteRepository) DeleteOutboundRoute(ctx context.Context, domain, name string) error {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	result, err := r.db.ExecContext(ctx, `
DELETE FROM outbound_routes WHERE domain = ? AND name = ?`, domain, name)
	if err != nil {
		return fmt.Errorf("delete outbound route %s/%s: %w", domain, name, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrOutboundRouteNotFound
	}
	return nil
}

func (r *OutboundRouteRepository) ensureTrunk(ctx context.Context, route OutboundRoute) error {
	trunk, err := (&TrunkRepository{db: r.db}).GetTrunk(ctx, route.Domain, route.TrunkName)
	if err != nil {
		return err
	}
	if !trunk.Enabled {
		return fmt.Errorf("%w: trunk %q is disabled", ErrOutboundRouteInvalid, route.TrunkName)
	}
	return nil
}

func scanOutboundRoute(row rowScanner) (*OutboundRoute, error) {
	var (
		route   OutboundRoute
		enabled int
	)
	if err := row.Scan(
		&route.Domain, &route.Name, &route.Priority, &route.MatchPrefix,
		&route.StripDigits, &route.Prepend, &route.TrunkName, &route.CallerIDMode,
		&route.CallerIDNumber, &enabled, &route.Version, &route.CreatedAt, &route.UpdatedAt,
	); err != nil {
		return nil, err
	}
	route.Enabled = enabled != 0
	return &route, nil
}

func (r *OutboundRouteRepository) ListAllOutboundRoutes(ctx context.Context) ([]OutboundRoute, error) {
	rows, err := r.db.QueryContext(ctx, outboundSelect+`
ORDER BY domain, priority, name`)
	if err != nil {
		return nil, fmt.Errorf("list all outbound routes: %w", err)
	}
	defer rows.Close()
	result := make([]OutboundRoute, 0)
	for rows.Next() {
		route, err := scanOutboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan all outbound routes: %w", err)
		}
		result = append(result, *route)
	}
	return result, rows.Err()
}
