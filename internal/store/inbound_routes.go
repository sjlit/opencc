package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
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
	Version     uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type InboundRouteRepository struct {
	db *sql.DB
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
	var (
		flowID      string
		flowVersion int
	)
	err := r.db.QueryRowContext(ctx, `
SELECT flow_id, flow_version
FROM inbound_routes
WHERE domain = ? AND destination = ? AND enabled = 1
LIMIT 1`, domain, destination).Scan(&flowID, &flowVersion)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", 0, false, nil
		}
		return "", 0, false, fmt.Errorf("lookup inbound route %s/%s: %w", domain, destination, err)
	}
	return flowID, flowVersion, true, nil
}

func (r *InboundRouteRepository) ListInboundRoutes(ctx context.Context, domain string) ([]InboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	rows, err := r.db.QueryContext(ctx, `
SELECT domain, destination, flow_id, flow_version, enabled, version, created_at, updated_at
FROM inbound_routes
WHERE domain = ?
ORDER BY destination`, domain)
	if err != nil {
		return nil, fmt.Errorf("list inbound routes %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]InboundRoute, 0)
	for rows.Next() {
		route, err := scanInboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan inbound route %s: %w", domain, err)
		}
		result = append(result, *route)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *InboundRouteRepository) GetInboundRoute(ctx context.Context, domain, destination string) (*InboundRoute, error) {
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return nil, ErrInboundRouteNotFound
	}
	route, err := scanInboundRoute(r.db.QueryRowContext(ctx, `
SELECT domain, destination, flow_id, flow_version, enabled, version, created_at, updated_at
FROM inbound_routes
WHERE domain = ? AND destination = ?
LIMIT 1`, domain, destination))
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrInboundRouteNotFound
		}
		return nil, fmt.Errorf("get inbound route %s/%s: %w", domain, destination, err)
	}
	return route, nil
}

func (r *InboundRouteRepository) CreateInboundRoute(ctx context.Context, route InboundRoute) error {
	route.Domain = normalizeFlowDomain(route.Domain)
	route.Destination = strings.TrimSpace(route.Destination)
	route.FlowID = strings.TrimSpace(route.FlowID)
	_, err := r.db.ExecContext(ctx, `
INSERT INTO inbound_routes (domain, destination, flow_id, flow_version, enabled)
VALUES (?, ?, ?, ?, ?)`,
		route.Domain, route.Destination, route.FlowID, route.FlowVersion, boolInt(route.Enabled))
	if err != nil {
		if isDuplicateKey(err) {
			return ErrInboundRouteExists
		}
		return fmt.Errorf("create inbound route %s/%s: %w", route.Domain, route.Destination, err)
	}
	return nil
}

func (r *InboundRouteRepository) UpdateInboundRoute(ctx context.Context, route InboundRoute) error {
	route.Domain = normalizeFlowDomain(route.Domain)
	route.Destination = strings.TrimSpace(route.Destination)
	route.FlowID = strings.TrimSpace(route.FlowID)
	query := `
UPDATE inbound_routes
SET flow_id = ?, flow_version = ?, enabled = ?, version = version + 1
WHERE domain = ? AND destination = ?`
	args := []any{route.FlowID, route.FlowVersion, boolInt(route.Enabled), route.Domain, route.Destination}
	if route.Version > 0 {
		query += " AND version = ?"
		args = append(args, route.Version)
	}
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("update inbound route %s/%s: %w", route.Domain, route.Destination, err)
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
SELECT version FROM inbound_routes WHERE domain = ? AND destination = ? LIMIT 1`,
		route.Domain, route.Destination).Scan(&current); err != nil {
		if err == sql.ErrNoRows {
			return ErrInboundRouteNotFound
		}
		return fmt.Errorf("check inbound route %s/%s: %w", route.Domain, route.Destination, err)
	}
	if route.Version > 0 {
		return ErrVersionConflict
	}
	return nil
}

func (r *InboundRouteRepository) DeleteInboundRoute(ctx context.Context, domain, destination string) error {
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	result, err := r.db.ExecContext(ctx, `
DELETE FROM inbound_routes WHERE domain = ? AND destination = ?`, domain, destination)
	if err != nil {
		return fmt.Errorf("delete inbound route %s/%s: %w", domain, destination, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrInboundRouteNotFound
	}
	return nil
}

func scanInboundRoute(row rowScanner) (*InboundRoute, error) {
	var (
		route   InboundRoute
		enabled int
	)
	if err := row.Scan(
		&route.Domain, &route.Destination, &route.FlowID, &route.FlowVersion,
		&enabled, &route.Version, &route.CreatedAt, &route.UpdatedAt,
	); err != nil {
		return nil, err
	}
	route.Enabled = enabled != 0
	return &route, nil
}

func (r *InboundRouteRepository) ListAllInboundRoutes(ctx context.Context) ([]InboundRoute, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT domain, destination, flow_id, flow_version, enabled, version, created_at, updated_at
FROM inbound_routes
ORDER BY domain, destination`)
	if err != nil {
		return nil, fmt.Errorf("list all inbound routes: %w", err)
	}
	defer rows.Close()
	result := make([]InboundRoute, 0)
	for rows.Next() {
		route, err := scanInboundRoute(rows)
		if err != nil {
			return nil, fmt.Errorf("scan all inbound routes: %w", err)
		}
		result = append(result, *route)
	}
	return result, rows.Err()
}
