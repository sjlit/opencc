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
	var total int64
	if err := cdrCallQuery(r.db.WithContext(ctx), filter).Count(&total).Error; err != nil {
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

	var rows []model.CDRCall
	if err := cdrCallQuery(r.db.WithContext(ctx), filter).
		Order("start_epoch DESC, id DESC").
		Limit(limit).
		Offset(offset).
		Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list cdr calls: %w", err)
	}
	calls := make([]CDRCall, 0, len(rows))
	for _, row := range rows {
		calls = append(calls, cdrCallFromModel(row))
	}
	return calls, total, nil
}

func cdrCallQuery(db *gorm.DB, filter CDRCallFilter) *gorm.DB {
	query := db.Model(&model.CDRCall{}).
		Where("domain = ?", normalizeFlowDomain(filter.Domain))
	if value := strings.TrimSpace(filter.Node); value != "" {
		query = query.Where("node = ?", value)
	}
	if value := strings.TrimSpace(filter.Caller); value != "" {
		query = query.Where("caller = ?", value)
	}
	if value := strings.TrimSpace(filter.Callee); value != "" {
		query = query.Where("callee = ?", value)
	}
	if value := strings.TrimSpace(filter.Device); value != "" {
		query = query.Where("device = ?", value)
	}
	if value := strings.TrimSpace(filter.Status); value != "" {
		query = query.Where("status = ?", value)
	}
	if value := strings.TrimSpace(filter.Direction); value != "" {
		query = query.Where("direction = ?", value)
	}
	if filter.From > 0 {
		query = query.Where("start_epoch >= ?", filter.From)
	}
	if filter.To > 0 {
		query = query.Where("start_epoch <= ?", filter.To)
	}
	return query
}

// GetCall returns a call with its legs and flow node executions.
func (r *CDRRepository) GetCall(ctx context.Context, domain, node, callUUID string) (*CDRCallDetail, error) {
	domain = normalizeFlowDomain(domain)
	callUUID = strings.TrimSpace(callUUID)
	if callUUID == "" {
		return nil, ErrCDRNotFound
	}

	query := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Where("domain = ? AND call_uuid = ?", domain, callUUID)
	if node = strings.TrimSpace(node); node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRCall
	if err := query.Order("id").Limit(2).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("get cdr call %s: %w", callUUID, err)
	}
	switch len(rows) {
	case 0:
		return nil, ErrCDRNotFound
	case 1:
	default:
		return nil, ErrCDRAmbiguous
	}

	detail := &CDRCallDetail{Call: cdrCallFromModel(rows[0])}
	var err error
	if detail.Legs, err = r.listLegs(ctx, domain, node, callUUID); err != nil {
		return nil, err
	}
	if detail.Flows, err = r.listFlows(ctx, domain, node, callUUID); err != nil {
		return nil, err
	}
	return detail, nil
}

func (r *CDRRepository) listLegs(ctx context.Context, domain, node, callUUID string) ([]CDRLeg, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRLeg{}).
		Where("domain = ? AND call_uuid = ?", domain, callUUID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRLeg
	if err := query.Order("start_epoch, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr legs %s: %w", callUUID, err)
	}
	legs := make([]CDRLeg, 0, len(rows))
	for _, row := range rows {
		legs = append(legs, CDRLeg{
			Node:        row.Node,
			LegUUID:     row.LegUUID,
			Domain:      row.Domain,
			Device:      row.Device,
			Direction:   row.Direction,
			Status:      row.Status,
			StartEpoch:  row.StartEpoch,
			AnswerEpoch: row.AnswerEpoch,
			HangupEpoch: row.HangupEpoch,
			HangupCause: row.HangupCause,
			CreatedAt:   row.CreatedAt,
			UpdatedAt:   row.UpdatedAt,
		})
	}
	return legs, nil
}

func (r *CDRRepository) listFlows(ctx context.Context, domain, node, callUUID string) ([]CDRFlow, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRFlow{}).
		Where("domain = ? AND call_uuid = ?", domain, callUUID)
	if node != "" {
		query = query.Where("fs_node = ?", node)
	}
	var rows []model.CDRFlow
	if err := query.Order("start_epoch, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr flows %s: %w", callUUID, err)
	}
	flows := make([]CDRFlow, 0, len(rows))
	for _, row := range rows {
		flows = append(flows, CDRFlow{
			FSNode:     row.FSNode,
			NodeID:     row.NodeID,
			Name:       row.Name,
			Type:       row.Type,
			Arguments:  row.Arguments,
			Result:     row.Result,
			Error:      row.Error,
			StartEpoch: row.StartEpoch,
			EndEpoch:   row.EndEpoch,
			CreatedAt:  row.CreatedAt,
		})
	}
	return flows, nil
}

func cdrCallFromModel(row model.CDRCall) CDRCall {
	return CDRCall{
		Node:        row.Node,
		CallUUID:    row.CallUUID,
		Domain:      row.Domain,
		Direction:   row.Direction,
		Caller:      row.Caller,
		Callee:      row.Callee,
		Device:      row.Device,
		Status:      row.Status,
		StartEpoch:  row.StartEpoch,
		AnswerEpoch: row.AnswerEpoch,
		HangupEpoch: row.HangupEpoch,
		BillSeconds: row.BillSeconds,
		HangupCause: row.HangupCause,
		Interrupted: row.Interrupted,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}
}
