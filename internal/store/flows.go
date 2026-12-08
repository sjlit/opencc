package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/ivr"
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
	Definition ivr.Flow
}

type FlowRepository struct {
	db *sql.DB
}

func (s *Store) Flows() *FlowRepository {
	return &FlowRepository{db: s.db}
}

// LoadFlow loads one enabled flow version for a domain. When a
// domain-specific default flow does not exist, it falls back to the default
// domain so every domain can share the seeded flow without duplicating rows.
// Non-default flow IDs never cross domains.
func (r *FlowRepository) LoadFlow(ctx context.Context, domain, flowID string, version int) (*ivr.Flow, error) {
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

func (r *FlowRepository) loadFlowRow(ctx context.Context, domain, flowID string, version int) (*ivr.Flow, error) {
	var (
		definition string
		dbVersion  int
	)
	err := r.db.QueryRowContext(ctx, `
SELECT definition, version
FROM flows
WHERE domain = ? AND flow_id = ? AND enabled = 1
  AND (? = 0 OR version = ?)
ORDER BY version DESC
LIMIT 1`, domain, flowID, version, version).Scan(&definition, &dbVersion)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ivr.ErrFlowNotFound
		}
		return nil, fmt.Errorf("load flow %s/%s: %w", domain, flowID, err)
	}
	var flow ivr.Flow
	if err := json.Unmarshal([]byte(definition), &flow); err != nil {
		return nil, fmt.Errorf("decode flow %s/%s: %w", domain, flowID, err)
	}
	if flow.Domain == "" {
		flow.Domain = domain
	}
	if flow.ID == "" {
		flow.ID = flowID
	}
	// The database row is authoritative; a definition may omit version.
	flow.Version = dbVersion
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
	query := `SELECT domain, flow_id, name, version, enabled, definition, created_at, updated_at
FROM flows WHERE domain = ? AND flow_id = ?`
	args := []any{domain, flowID}
	if version == 0 {
		query += ` AND enabled = 1 ORDER BY version DESC LIMIT 1`
	} else {
		query += ` AND version = ? ORDER BY version DESC LIMIT 1`
		args = append(args, version)
	}
	var (
		item       FlowVersion
		definition string
		enabled    int
	)
	err := r.db.QueryRowContext(ctx, query, args...).Scan(
		&item.Domain, &item.FlowID, &item.Name, &item.Version, &enabled,
		&definition, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ivr.ErrFlowNotFound
		}
		return nil, fmt.Errorf("load flow %s/%s/%d: %w", domain, flowID, version, err)
	}
	item.Enabled = enabled != 0
	if err := json.Unmarshal([]byte(definition), &item.Definition); err != nil {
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
	rows, err := r.db.QueryContext(ctx, `
SELECT flow_id, name, version, enabled, updated_at
FROM flows
WHERE domain = ?
ORDER BY flow_id, version DESC`, domain)
	if err != nil {
		return nil, fmt.Errorf("list flows %s: %w", domain, err)
	}
	defer rows.Close()

	byID := make(map[string]*FlowSummary)
	for rows.Next() {
		var (
			flowID  string
			name    string
			version int
			enabled int
			updated time.Time
		)
		if err := rows.Scan(&flowID, &name, &version, &enabled, &updated); err != nil {
			return nil, fmt.Errorf("scan flow %s: %w", domain, err)
		}
		summary := byID[flowID]
		if summary == nil {
			summary = &FlowSummary{
				FlowID:        flowID,
				Name:          name,
				LatestVersion: version,
				LatestEnabled: enabled != 0,
				UpdatedAt:     updated,
			}
			byID[flowID] = summary
		}
		if enabled != 0 && version > summary.ActiveVersion {
			summary.ActiveVersion = version
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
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
	rows, err := r.db.QueryContext(ctx, `
SELECT domain, flow_id, name, version, enabled, created_at, updated_at
FROM flows
WHERE domain = ? AND flow_id = ?
ORDER BY version DESC`, domain, flowID)
	if err != nil {
		return nil, fmt.Errorf("list flow versions %s/%s: %w", domain, flowID, err)
	}
	defer rows.Close()
	result := make([]FlowVersionInfo, 0)
	for rows.Next() {
		var (
			item    FlowVersionInfo
			enabled int
		)
		if err := rows.Scan(
			&item.Domain, &item.FlowID, &item.Name, &item.Version, &enabled,
			&item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan flow version %s/%s: %w", domain, flowID, err)
		}
		item.Enabled = enabled != 0
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, ivr.ErrFlowNotFound
	}
	return result, nil
}

func (r *FlowRepository) CreateFlow(ctx context.Context, domain string, flow ivr.Flow) (*FlowVersion, error) {
	domain = normalizeFlowDomain(domain)
	flow.Domain = domain
	flow.Version = 1
	if flow.ID == "" {
		return nil, fmt.Errorf("%w: flow id is required", ErrFlowInvalid)
	}
	if err := flow.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFlowInvalid, err)
	}
	definition, err := json.Marshal(flow)
	if err != nil {
		return nil, fmt.Errorf("encode flow %s/%s: %w", domain, flow.ID, err)
	}
	_, err = r.db.ExecContext(ctx, `
INSERT INTO flows (domain, flow_id, name, version, definition, enabled)
VALUES (?, ?, ?, ?, ?, 1)`, domain, flow.ID, flow.Name, flow.Version, string(definition))
	if err != nil {
		if isDuplicateKey(err) {
			return nil, ErrFlowExists
		}
		return nil, fmt.Errorf("create flow %s/%s: %w", domain, flow.ID, err)
	}
	return r.LoadFlowVersion(ctx, domain, flow.ID, flow.Version)
}

func (r *FlowRepository) CreateFlowVersion(ctx context.Context, domain, flowID string, flow ivr.Flow) (*FlowVersion, error) {
	domain = normalizeFlowDomain(domain)
	if flowID == "" {
		return nil, ivr.ErrFlowNotFound
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("begin flow version transaction: %w", err)
		}
		var (
			latestVersion int
			latestName    string
		)
		err = tx.QueryRowContext(ctx, `
SELECT version, name FROM flows
WHERE domain = ? AND flow_id = ?
ORDER BY version DESC
LIMIT 1
FOR UPDATE`, domain, flowID).Scan(&latestVersion, &latestName)
		if err != nil {
			_ = tx.Rollback()
			if err == sql.ErrNoRows {
				return nil, ivr.ErrFlowNotFound
			}
			return nil, fmt.Errorf("load latest flow %s/%s: %w", domain, flowID, err)
		}
		flow.Domain = domain
		flow.ID = flowID
		flow.Version = latestVersion + 1
		if flow.Name == "" {
			flow.Name = latestName
		}
		if err := flow.Validate(); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("%w: %v", ErrFlowInvalid, err)
		}
		definition, err := json.Marshal(flow)
		if err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("encode flow %s/%s/%d: %w", domain, flowID, flow.Version, err)
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO flows (domain, flow_id, name, version, definition, enabled)
VALUES (?, ?, ?, ?, ?, 1)`, domain, flowID, flow.Name, flow.Version, string(definition))
		if err != nil {
			_ = tx.Rollback()
			if isDuplicateKey(err) {
				lastErr = err
				continue
			}
			return nil, fmt.Errorf("create flow version %s/%s: %w", domain, flowID, err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit flow version %s/%s: %w", domain, flowID, err)
		}
		return r.LoadFlowVersion(ctx, domain, flowID, flow.Version)
	}
	return nil, fmt.Errorf("create flow version %s/%s: %w", domain, flowID, lastErr)
}

func (r *FlowRepository) SetFlowVersionEnabled(ctx context.Context, domain, flowID string, version int, enabled bool) error {
	domain = normalizeFlowDomain(domain)
	if flowID == "" || version <= 0 {
		return ErrFlowVersionNotFound
	}
	result, err := r.db.ExecContext(ctx, `
UPDATE flows SET enabled = ?
WHERE domain = ? AND flow_id = ? AND version = ?`,
		boolInt(enabled), domain, flowID, version)
	if err != nil {
		return fmt.Errorf("set flow %s/%s/%d enabled: %w", domain, flowID, version, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows > 0 {
		return nil
	}
	// MySQL returns zero affected rows when the value did not change.
	var exists int
	if err := r.db.QueryRowContext(ctx, `
SELECT 1 FROM flows WHERE domain = ? AND flow_id = ? AND version = ? LIMIT 1`,
		domain, flowID, version).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return ErrFlowVersionNotFound
		}
		return fmt.Errorf("check flow %s/%s/%d: %w", domain, flowID, version, err)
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
