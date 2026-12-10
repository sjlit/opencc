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
	Node                  string
	CallUUID              string
	Domain                string
	Direction             string
	Caller                string
	Callee                string
	Device                string
	LastAgent             string
	LastQueue             string
	Status                string
	EndReason             string
	StartEpoch            int64
	AnswerEpoch           int64
	FirstAgentAnswerEpoch int64
	HangupEpoch           int64
	BillSeconds           int64
	AgentTalkSeconds      int64
	QueueWaitSeconds      int64
	TransferCount         int
	HangupCause           string
	Interrupted           bool
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type CDRLeg struct {
	Node           string
	LegUUID        string
	Domain         string
	Device         string
	Role           string
	Trunk          string
	Gateway        string
	Direction      string
	Status         string
	QueueAttemptID string
	Queue          string
	RecordingID    string
	Primary        bool
	StartEpoch     int64
	AnswerEpoch    int64
	BridgedEpoch   int64
	HangupEpoch    int64
	BillSeconds    int64
	HangupCause    string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CDRQueueAttemptFilter selects queue attempts. Domain is required.
type CDRQueueAttemptFilter struct {
	Domain string
	Node   string
	Queue  string
	Result string
	From   int64
	To     int64
	Limit  int
	Offset int
}

type CDRQueueAttempt struct {
	ID                  string
	Domain              string
	Node                string
	CallUUID            string
	Queue               string
	EnqueueEpoch        int64
	DequeueEpoch        int64
	WaitSeconds         int64
	MaxWaitSeconds      int64
	ServiceLevelSeconds int64
	Result              string
	AnsweredLegUUID     string
	Final               bool
	CreatedAt           time.Time
	UpdatedAt           time.Time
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
	Call          CDRCall
	Legs          []CDRLeg
	QueueAttempts []CDRQueueAttempt
	Flows         []CDRFlow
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
	offset := max(filter.Offset, 0)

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
	if err := r.populateQueueWaits(ctx, filter.Domain, calls); err != nil {
		return nil, 0, err
	}
	return calls, total, nil
}

// populateQueueWaits fills the denormalized summary from the authoritative
// queue attempt rows for the current page. It avoids an N+1 query per call.
func (r *CDRRepository) populateQueueWaits(
	ctx context.Context,
	domain string,
	calls []CDRCall,
) error {
	if len(calls) == 0 {
		return nil
	}
	ids := make([]string, 0, len(calls))
	seen := make(map[string]struct{}, len(calls))
	for _, call := range calls {
		if _, ok := seen[call.CallUUID]; ok {
			continue
		}
		seen[call.CallUUID] = struct{}{}
		ids = append(ids, call.CallUUID)
	}
	type row struct {
		Node         string
		CallUUID     string
		Queue        string
		EnqueueEpoch int64
		WaitSeconds  int64
	}
	var rows []row
	if err := r.db.WithContext(ctx).
		Model(&model.CDRQueueAttempt{}).
		Select("node, call_uuid, queue, enqueue_epoch, wait_seconds").
		Where("domain = ? AND final = ? AND call_uuid IN ?",
			normalizeFlowDomain(domain), true, ids).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("load cdr queue summaries: %w", err)
	}
	totals := make(map[string]int64, len(rows))
	lastQueue := make(map[string]string, len(rows))
	lastEpoch := make(map[string]int64, len(rows))
	for _, item := range rows {
		key := item.Node + "\x00" + item.CallUUID
		totals[key] += item.WaitSeconds
		if item.EnqueueEpoch >= lastEpoch[key] {
			lastEpoch[key] = item.EnqueueEpoch
			lastQueue[key] = item.Queue
		}
	}
	for i := range calls {
		key := calls[i].Node + "\x00" + calls[i].CallUUID
		calls[i].QueueWaitSeconds = totals[key]
		if queue := lastQueue[key]; queue != "" {
			calls[i].LastQueue = queue
		}
	}
	return nil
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
	if detail.QueueAttempts, err = r.listQueueAttempts(ctx, domain, node, callUUID); err != nil {
		return nil, err
	}
	var queueWait int64
	var lastQueue string
	var lastEnqueue int64
	for _, attempt := range detail.QueueAttempts {
		queueWait += attempt.WaitSeconds
		if attempt.EnqueueEpoch >= lastEnqueue {
			lastEnqueue = attempt.EnqueueEpoch
			lastQueue = attempt.Queue
		}
	}
	detail.Call.QueueWaitSeconds = queueWait
	if lastQueue != "" {
		detail.Call.LastQueue = lastQueue
	}
	if detail.Flows, err = r.listFlows(ctx, domain, node, callUUID); err != nil {
		return nil, err
	}
	return detail, nil
}

// ListQueueAttempts returns one page of queue attempts plus the total count.
func (r *CDRRepository) ListQueueAttempts(
	ctx context.Context,
	filter CDRQueueAttemptFilter,
) ([]CDRQueueAttempt, int64, error) {
	base := r.db.WithContext(ctx)
	var total int64
	if err := cdrQueueAttemptQuery(base, filter).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count cdr queue attempts: %w", err)
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultCDRPageSize
	}
	if limit > maxCDRPageSize {
		limit = maxCDRPageSize
	}
	offset := max(filter.Offset, 0)
	var rows []model.CDRQueueAttempt
	if err := cdrQueueAttemptQuery(base, filter).
		Order("enqueue_epoch DESC, id DESC").
		Limit(limit).
		Offset(offset).
		Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list cdr queue attempts: %w", err)
	}
	attempts := make([]CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, cdrQueueAttemptFromModel(row))
	}
	return attempts, total, nil
}

func cdrQueueAttemptQuery(db *gorm.DB, filter CDRQueueAttemptFilter) *gorm.DB {
	query := db.Model(&model.CDRQueueAttempt{}).
		Where("domain = ?", normalizeFlowDomain(filter.Domain))
	if value := strings.TrimSpace(filter.Node); value != "" {
		query = query.Where("node = ?", value)
	}
	if value := strings.TrimSpace(filter.Queue); value != "" {
		query = query.Where("queue = ?", value)
	}
	if value := strings.TrimSpace(filter.Result); value != "" {
		query = query.Where("result = ?", value)
	}
	if filter.From > 0 {
		query = query.Where("enqueue_epoch >= ?", filter.From)
	}
	if filter.To > 0 {
		query = query.Where("enqueue_epoch <= ?", filter.To)
	}
	return query
}

func cdrQueueAttemptFromModel(row model.CDRQueueAttempt) CDRQueueAttempt {
	return CDRQueueAttempt{
		ID:                  row.ID,
		Domain:              row.Domain,
		Node:                row.Node,
		CallUUID:            row.CallUUID,
		Queue:               row.Queue,
		EnqueueEpoch:        row.EnqueueEpoch,
		DequeueEpoch:        row.DequeueEpoch,
		WaitSeconds:         row.WaitSeconds,
		MaxWaitSeconds:      row.MaxWaitSeconds,
		ServiceLevelSeconds: row.ServiceLevelSeconds,
		Result:              row.Result,
		AnsweredLegUUID:     derefString(row.AnsweredLegUUID),
		Final:               row.Final,
		CreatedAt:           row.CreatedAt,
		UpdatedAt:           row.UpdatedAt,
	}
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
			Node:           row.Node,
			LegUUID:        row.LegUUID,
			Domain:         row.Domain,
			Device:         row.Device,
			Role:           row.Role,
			Trunk:          row.Trunk,
			Gateway:        row.Gateway,
			Direction:      row.Direction,
			Status:         row.Status,
			QueueAttemptID: derefString(row.QueueAttemptID),
			Queue:          row.Queue,
			RecordingID:    derefString(row.RecordingID),
			Primary:        row.Primary,
			StartEpoch:     row.StartEpoch,
			AnswerEpoch:    row.AnswerEpoch,
			BridgedEpoch:   row.BridgedEpoch,
			HangupEpoch:    row.HangupEpoch,
			BillSeconds:    row.BillSeconds,
			HangupCause:    row.HangupCause,
			CreatedAt:      row.CreatedAt,
			UpdatedAt:      row.UpdatedAt,
		})
	}
	return legs, nil
}

func (r *CDRRepository) listQueueAttempts(
	ctx context.Context,
	domain, node, callUUID string,
) ([]CDRQueueAttempt, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Where("domain = ? AND call_uuid = ?", domain, callUUID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRQueueAttempt
	if err := query.Order("enqueue_epoch, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr queue attempts %s: %w", callUUID, err)
	}
	attempts := make([]CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, cdrQueueAttemptFromModel(row))
	}
	return attempts, nil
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
		Node:                  row.Node,
		CallUUID:              row.CallUUID,
		Domain:                row.Domain,
		Direction:             row.Direction,
		Caller:                row.Caller,
		Callee:                row.Callee,
		Device:                row.Device,
		LastAgent:             row.LastAgent,
		LastQueue:             row.LastQueue,
		Status:                row.Status,
		EndReason:             row.EndReason,
		StartEpoch:            row.StartEpoch,
		AnswerEpoch:           row.AnswerEpoch,
		FirstAgentAnswerEpoch: row.FirstAgentAnswerEpoch,
		HangupEpoch:           row.HangupEpoch,
		BillSeconds:           row.BillSeconds,
		AgentTalkSeconds:      row.AgentTalkSeconds,
		QueueWaitSeconds:      row.QueueWaitSeconds,
		TransferCount:         row.TransferCount,
		HangupCause:           row.HangupCause,
		Interrupted:           row.Interrupted,
		CreatedAt:             row.CreatedAt,
		UpdatedAt:             row.UpdatedAt,
	}
}
