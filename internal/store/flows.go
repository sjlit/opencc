package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/sjlit/opencc/internal/ivr"
)

type FlowRepository struct {
	db *sql.DB
}

func (s *Store) Flows() *FlowRepository {
	return &FlowRepository{db: s.db}
}

// LoadFlow loads one flow version for a domain. When a domain-specific
// default flow does not exist, it falls back to the default domain so every
// domain can share the seeded flow without duplicating rows. Non-default flow
// IDs never cross domains.
func (r *FlowRepository) LoadFlow(ctx context.Context, domain, flowID string, version int) (*ivr.Flow, error) {
	if flowID == "" {
		return nil, ivr.ErrFlowNotFound
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		domain = "default"
	}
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
