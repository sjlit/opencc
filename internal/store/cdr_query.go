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
	ErrCDRNotFound  = errors.New("cdr not found")
	ErrCDRAmbiguous = errors.New("cdr call exists on multiple nodes")
)

const (
	defaultCDRPageSize = 50
	maxCDRPageSize     = 500
)

// CDRCallFilter selects persisted calls for the query API. Domain is required
// and always applied; the rest are optional exact matches. From/To are epoch
// seconds and inclusive.
type CDRCallFilter struct {
	Domain    string
	Node      string
	Caller    string
	Callee    string
	Device    string
	Status    string
	Direction string
	From      int64
	To        int64
	Limit     int
	Offset    int
}

type CDRCall struct {
	Node        string
	CallUUID    string
	Domain      string
	Direction   string
	Caller      string
	Callee      string
	Device      string
	Status      string
	StartEpoch  int64
	AnswerEpoch int64
	HangupEpoch int64
	BillSeconds int64
	HangupCause string
	Interrupted bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type CDRLeg struct {
	Node        string
	LegUUID     string
	Domain      string
	Device      string
	Direction   string
	Status      string
	StartEpoch  int64
	AnswerEpoch int64
	HangupEpoch int64
	HangupCause string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type CDRFlow struct {
	FSNode     string
	NodeID     string
	Name       string
	Type       string
	Arguments  string
	Result     string
	Error      string
	StartEpoch int64
	EndEpoch   int64
	CreatedAt  time.Time
}

type CDRCallDetail struct {
	Call  CDRCall
	Legs  []CDRLeg
	Flows []CDRFlow
}

// ListCalls returns one page of calls plus the total number of matching rows.
func (r *CDRRepository) ListCalls(ctx context.Context, filter CDRCallFilter) ([]CDRCall, int64, error) {
	where, args := cdrCallWhere(filter)
	var total int64
	if err := r.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM cdr_calls WHERE "+where, args...,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count cdr calls: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = defaultCDRPageSize
	}
	if limit > maxCDRPageSize {
		limit = maxCDRPageSize
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	query := `
SELECT node, call_uuid, domain, direction, caller, callee, device, status,
       start_epoch, answer_epoch, hangup_epoch, bill_seconds, hangup_cause,
       interrupted, created_at, updated_at
FROM cdr_calls
WHERE ` + where + `
ORDER BY start_epoch DESC, id DESC
LIMIT ? OFFSET ?`
	rows, err := r.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list cdr calls: %w", err)
	}
	defer rows.Close()

	calls := make([]CDRCall, 0, limit)
	for rows.Next() {
		call, err := scanCDRCall(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan cdr call: %w", err)
		}
		calls = append(calls, *call)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list cdr calls: %w", err)
	}
	return calls, total, nil
}

// GetCall returns a call with its legs and flow node executions.
func (r *CDRRepository) GetCall(ctx context.Context, domain, node, callUUID string) (*CDRCallDetail, error) {
	domain = normalizeFlowDomain(domain)
	callUUID = strings.TrimSpace(callUUID)
	if callUUID == "" {
		return nil, ErrCDRNotFound
	}

	where := "domain = ? AND call_uuid = ?"
	args := []any{domain, callUUID}
	if node = strings.TrimSpace(node); node != "" {
		where += " AND node = ?"
		args = append(args, node)
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT node, call_uuid, domain, direction, caller, callee, device, status,
       start_epoch, answer_epoch, hangup_epoch, bill_seconds, hangup_cause,
       interrupted, created_at, updated_at
FROM cdr_calls
WHERE `+where+`
ORDER BY id
LIMIT 2`, args...)
	if err != nil {
		return nil, fmt.Errorf("get cdr call %s: %w", callUUID, err)
	}
	defer rows.Close()

	calls := make([]CDRCall, 0, 2)
	for rows.Next() {
		call, err := scanCDRCall(rows)
		if err != nil {
			return nil, fmt.Errorf("scan cdr call %s: %w", callUUID, err)
		}
		calls = append(calls, *call)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("get cdr call %s: %w", callUUID, err)
	}
	switch len(calls) {
	case 0:
		return nil, ErrCDRNotFound
	case 1:
	default:
		return nil, ErrCDRAmbiguous
	}

	detail := &CDRCallDetail{Call: calls[0]}
	if detail.Legs, err = r.listLegs(ctx, domain, node, callUUID); err != nil {
		return nil, err
	}
	if detail.Flows, err = r.listFlows(ctx, domain, node, callUUID); err != nil {
		return nil, err
	}
	return detail, nil
}

func (r *CDRRepository) listLegs(ctx context.Context, domain, node, callUUID string) ([]CDRLeg, error) {
	where := "domain = ? AND call_uuid = ?"
	args := []any{domain, callUUID}
	if node != "" {
		where += " AND node = ?"
		args = append(args, node)
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT node, leg_uuid, domain, device, direction, status,
       start_epoch, answer_epoch, hangup_epoch, hangup_cause, created_at, updated_at
FROM cdr_legs
WHERE `+where+`
ORDER BY start_epoch, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list cdr legs %s: %w", callUUID, err)
	}
	defer rows.Close()

	legs := make([]CDRLeg, 0, 2)
	for rows.Next() {
		var leg CDRLeg
		if err = rows.Scan(
			&leg.Node, &leg.LegUUID, &leg.Domain, &leg.Device, &leg.Direction,
			&leg.Status, &leg.StartEpoch, &leg.AnswerEpoch, &leg.HangupEpoch,
			&leg.HangupCause, &leg.CreatedAt, &leg.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cdr leg %s: %w", callUUID, err)
		}
		legs = append(legs, leg)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list cdr legs %s: %w", callUUID, err)
	}
	return legs, nil
}

func (r *CDRRepository) listFlows(ctx context.Context, domain, node, callUUID string) ([]CDRFlow, error) {
	where := "domain = ? AND call_uuid = ?"
	args := []any{domain, callUUID}
	if node != "" {
		where += " AND fs_node = ?"
		args = append(args, node)
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT fs_node, node_id, name, type, arguments, result, error,
       start_epoch, end_epoch, created_at
FROM cdr_flows
WHERE `+where+`
ORDER BY start_epoch, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list cdr flows %s: %w", callUUID, err)
	}
	defer rows.Close()

	flows := make([]CDRFlow, 0, 8)
	for rows.Next() {
		var flow CDRFlow
		if err = rows.Scan(
			&flow.FSNode, &flow.NodeID, &flow.Name, &flow.Type, &flow.Arguments,
			&flow.Result, &flow.Error, &flow.StartEpoch, &flow.EndEpoch,
			&flow.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cdr flow %s: %w", callUUID, err)
		}
		flows = append(flows, flow)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list cdr flows %s: %w", callUUID, err)
	}
	return flows, nil
}

func cdrCallWhere(filter CDRCallFilter) (string, []any) {
	clauses := []string{"domain = ?"}
	args := []any{normalizeFlowDomain(filter.Domain)}
	if value := strings.TrimSpace(filter.Node); value != "" {
		clauses = append(clauses, "node = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Caller); value != "" {
		clauses = append(clauses, "caller = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Callee); value != "" {
		clauses = append(clauses, "callee = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Device); value != "" {
		clauses = append(clauses, "device = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Status); value != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Direction); value != "" {
		clauses = append(clauses, "direction = ?")
		args = append(args, value)
	}
	if filter.From > 0 {
		clauses = append(clauses, "start_epoch >= ?")
		args = append(args, filter.From)
	}
	if filter.To > 0 {
		clauses = append(clauses, "start_epoch <= ?")
		args = append(args, filter.To)
	}
	return strings.Join(clauses, " AND "), args
}

type cdrCallScanner interface {
	Scan(dest ...any) error
}

func scanCDRCall(row cdrCallScanner) (*CDRCall, error) {
	var call CDRCall
	var interrupted int
	if err := row.Scan(
		&call.Node, &call.CallUUID, &call.Domain, &call.Direction, &call.Caller,
		&call.Callee, &call.Device, &call.Status, &call.StartEpoch,
		&call.AnswerEpoch, &call.HangupEpoch, &call.BillSeconds,
		&call.HangupCause, &interrupted, &call.CreatedAt, &call.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrCDRNotFound
		}
		return nil, err
	}
	call.Interrupted = interrupted != 0
	return &call, nil
}
