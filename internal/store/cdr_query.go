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
// and always applied; the rest are optional exact matches. From/To form a
// half-open time range [From, To).
type CDRCallFilter struct {
	Domain                string
	Node                  string
	Caller                string
	Callee                string
	CallerDeviceNumber    string
	LastAgentUserID       uint64
	LastAgentDeviceNumber string
	State                 string
	EndReason             string
	Direction             string
	DispositionCode       string
	From                  time.Time
	To                    time.Time
	Limit                 int
	Offset                int
}

type CDRCall struct {
	Node                  string
	CallID                string
	Domain                string
	Direction             string
	Caller                string
	Callee                string
	CallerDeviceNumber    string
	LastAgentUserID       uint64
	LastAgentUsername     string
	LastAgentDeviceNumber string
	LastQueueName         string
	State                 string
	EndReason             string
	StartedAt             time.Time
	AnsweredAt            time.Time
	FirstAgentAnsweredAt  time.Time
	HangupAt              time.Time
	BillSeconds           int64
	AgentTalkSeconds      int64
	QueueWaitSeconds      int64
	TransferCount         int
	HangupCause           string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	// Disposition is the wrap-up outcome an agent filed for the call, if any.
	Disposition *CallDisposition
}

type CDRLeg struct {
	Node           string
	CallID         string
	LegID          string
	Domain         string
	DeviceNumber   string
	UserID         uint64
	LegRole        string
	TrunkName      string
	GatewayName    string
	Direction      string
	State          string
	QueueAttemptID string
	QueueName      string
	RecordingID    string
	Primary        bool
	StartedAt      time.Time
	AnsweredAt     time.Time
	BridgedAt      time.Time
	HangupAt       time.Time
	BillSeconds    int64
	HangupCause    string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CDRQueueAttemptFilter selects queue attempts. Domain is required.
type CDRQueueAttemptFilter struct {
	Domain       string
	Node         string
	QueueName    string
	UserID       uint64
	DeviceNumber string
	Result       string
	From         time.Time
	To           time.Time
	Limit        int
	Offset       int
}

type CDRQueueAttempt struct {
	ID                        string
	Domain                    string
	Node                      string
	CallID                    string
	QueueName                 string
	EnqueuedAt                time.Time
	DequeuedAt                time.Time
	WaitSeconds               int64
	MaxWaitSeconds            int64
	ServiceLevelTargetSeconds int64
	Result                    string
	AnsweredLegID             string
	AnsweredDeviceNumber      string
	AnsweredUserID            uint64
	Finished                  bool
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
}

type CDRFlow struct {
	Node        string
	RunID       string
	FlowID      string
	FlowVersion int
	FlowNodeID  string
	Seq         int
	Title       string
	Runnable    string
	Arguments   string
	Result      string
	Error       string
	StartedAt   time.Time
	EndedAt     time.Time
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
		Order("started_at DESC, id DESC").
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
	if err := r.populateDispositions(ctx, filter.Domain, calls); err != nil {
		return nil, 0, err
	}
	return calls, total, nil
}

// populateDispositions attaches the agent-filed wrap-up outcome of the current
// page's calls.
func (r *CDRRepository) populateDispositions(ctx context.Context, domain string, calls []CDRCall) error {
	if len(calls) == 0 {
		return nil
	}
	refs := make([]CallRef, 0, len(calls))
	for _, call := range calls {
		refs = append(refs, CallRef{Node: call.Node, CallID: call.CallID})
	}
	dispositions, err := (&DispositionRepository{db: r.db}).ListCallDispositions(ctx, domain, refs)
	if err != nil {
		return err
	}
	for i := range calls {
		if disposition, ok := dispositions[CallRef{Node: calls[i].Node, CallID: calls[i].CallID}]; ok {
			calls[i].Disposition = &disposition
		}
	}
	return nil
}

// populateQueueWaits fills the denormalized summary from the authoritative
// queue attempt rows for the current page.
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
		if _, ok := seen[call.CallID]; ok {
			continue
		}
		seen[call.CallID] = struct{}{}
		ids = append(ids, call.CallID)
	}
	type row struct {
		Node        string
		CallID      string
		QueueName   string
		EnqueuedAt  time.Time
		WaitSeconds int64
	}
	var rows []row
	if err := r.db.WithContext(ctx).
		Model(&model.CDRQueueAttempt{}).
		Select("node, call_id, queue_name, enqueued_at, wait_seconds").
		Where("domain = ? AND finished = ? AND call_id IN ?",
			normalizeFlowDomain(domain), true, ids).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("load cdr queue summaries: %w", err)
	}
	totals := make(map[string]int64, len(rows))
	lastQueue := make(map[string]string, len(rows))
	lastAt := make(map[string]time.Time, len(rows))
	for _, item := range rows {
		key := item.Node + "\x00" + item.CallID
		totals[key] += item.WaitSeconds
		if !item.EnqueuedAt.Before(lastAt[key]) {
			lastAt[key] = item.EnqueuedAt
			lastQueue[key] = item.QueueName
		}
	}
	for i := range calls {
		key := calls[i].Node + "\x00" + calls[i].CallID
		calls[i].QueueWaitSeconds = totals[key]
		if queue := lastQueue[key]; queue != "" {
			calls[i].LastQueueName = queue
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
	if value := strings.TrimSpace(filter.CallerDeviceNumber); value != "" {
		query = query.Where("caller_device_number = ?", value)
	}
	if filter.LastAgentUserID != 0 {
		query = query.Where("last_agent_user_id = ?", filter.LastAgentUserID)
	}
	if value := strings.TrimSpace(filter.LastAgentDeviceNumber); value != "" {
		query = query.Where("last_agent_device_number = ?", value)
	}
	if value := strings.TrimSpace(filter.State); value != "" {
		query = query.Where("state = ?", value)
	}
	if value := strings.TrimSpace(filter.EndReason); value != "" {
		query = query.Where("end_reason = ?", value)
	}
	if value := strings.TrimSpace(filter.Direction); value != "" {
		query = query.Where("direction = ?", value)
	}
	if value := strings.TrimSpace(filter.DispositionCode); value != "" {
		sub := db.Table("call_dispositions").Select("1").
			Where("call_dispositions.domain = ? AND call_dispositions.code = ?", normalizeFlowDomain(filter.Domain), value).
			Where("call_dispositions.node = cdr_calls.node AND call_dispositions.call_id = cdr_calls.call_id")
		query = query.Where("EXISTS (?)", sub)
	}
	if !filter.From.IsZero() {
		query = query.Where("started_at >= ?", filter.From)
	}
	if !filter.To.IsZero() {
		query = query.Where("started_at < ?", filter.To)
	}
	return query
}

// GetCall returns a call with its legs, queue attempts and flow executions.
func (r *CDRRepository) GetCall(ctx context.Context, domain, node, callID string) (*CDRCallDetail, error) {
	domain = normalizeFlowDomain(domain)
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return nil, ErrCDRNotFound
	}

	query := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Where("domain = ? AND call_id = ?", domain, callID)
	if node = strings.TrimSpace(node); node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRCall
	if err := query.Order("id").Limit(2).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("get cdr call %s: %w", callID, err)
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
	if detail.Legs, err = r.listLegs(ctx, domain, node, callID); err != nil {
		return nil, err
	}
	if detail.QueueAttempts, err = r.listQueueAttempts(ctx, domain, node, callID); err != nil {
		return nil, err
	}
	var queueWait int64
	var lastQueue string
	var lastEnqueue time.Time
	for _, attempt := range detail.QueueAttempts {
		queueWait += attempt.WaitSeconds
		if !attempt.EnqueuedAt.Before(lastEnqueue) {
			lastEnqueue = attempt.EnqueuedAt
			lastQueue = attempt.QueueName
		}
	}
	detail.Call.QueueWaitSeconds = queueWait
	if lastQueue != "" {
		detail.Call.LastQueueName = lastQueue
	}
	if detail.Flows, err = r.listFlows(ctx, domain, node, callID); err != nil {
		return nil, err
	}
	disposition, err := (&DispositionRepository{db: r.db}).GetCallDisposition(ctx, domain, rows[0].Node, callID)
	switch {
	case err == nil:
		detail.Call.Disposition = disposition
	case !errors.Is(err, ErrDispositionNotFound):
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
		Order("enqueued_at DESC, id DESC").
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
	if value := strings.TrimSpace(filter.QueueName); value != "" {
		query = query.Where("queue_name = ?", value)
	}
	if filter.UserID != 0 {
		query = query.Where("answered_user_id = ?", filter.UserID)
	}
	if value := strings.TrimSpace(filter.DeviceNumber); value != "" {
		query = query.Where("answered_device_number = ?", value)
	}
	if value := strings.TrimSpace(filter.Result); value != "" {
		query = query.Where("result = ?", value)
	}
	if !filter.From.IsZero() {
		query = query.Where("enqueued_at >= ?", filter.From)
	}
	if !filter.To.IsZero() {
		query = query.Where("enqueued_at < ?", filter.To)
	}
	return query
}

func cdrQueueAttemptFromModel(row model.CDRQueueAttempt) CDRQueueAttempt {
	return CDRQueueAttempt{
		ID:                        row.ID,
		Domain:                    row.Domain,
		Node:                      row.Node,
		CallID:                    row.CallID,
		QueueName:                 row.QueueName,
		EnqueuedAt:                row.EnqueuedAt,
		DequeuedAt:                derefTime(row.DequeuedAt),
		WaitSeconds:               row.WaitSeconds,
		MaxWaitSeconds:            row.MaxWaitSeconds,
		ServiceLevelTargetSeconds: row.ServiceLevelTargetSeconds,
		Result:                    row.Result,
		AnsweredLegID:             derefString(row.AnsweredLegID),
		AnsweredDeviceNumber:      row.AnsweredDeviceNumber,
		AnsweredUserID:            row.AnsweredUserID,
		Finished:                  row.Finished,
		CreatedAt:                 row.CreatedAt,
		UpdatedAt:                 row.UpdatedAt,
	}
}

func (r *CDRRepository) listLegs(ctx context.Context, domain, node, callID string) ([]CDRLeg, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRLeg{}).
		Where("domain = ? AND call_id = ?", domain, callID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRLeg
	if err := query.Order("started_at, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr legs %s: %w", callID, err)
	}
	legs := make([]CDRLeg, 0, len(rows))
	for _, row := range rows {
		legs = append(legs, CDRLeg{
			Node:           row.Node,
			CallID:         row.CallID,
			LegID:          row.LegID,
			Domain:         row.Domain,
			DeviceNumber:   row.DeviceNumber,
			UserID:         row.UserID,
			LegRole:        row.LegRole,
			TrunkName:      row.TrunkName,
			GatewayName:    row.GatewayName,
			Direction:      row.Direction,
			State:          row.State,
			QueueAttemptID: derefString(row.QueueAttemptID),
			QueueName:      row.QueueName,
			RecordingID:    derefString(row.RecordingID),
			Primary:        row.Primary,
			StartedAt:      row.StartedAt,
			AnsweredAt:     derefTime(row.AnsweredAt),
			BridgedAt:      derefTime(row.BridgedAt),
			HangupAt:       derefTime(row.HangupAt),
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
	domain, node, callID string,
) ([]CDRQueueAttempt, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Where("domain = ? AND call_id = ?", domain, callID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRQueueAttempt
	if err := query.Order("enqueued_at, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr queue attempts %s: %w", callID, err)
	}
	attempts := make([]CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, cdrQueueAttemptFromModel(row))
	}
	return attempts, nil
}

func (r *CDRRepository) listFlows(ctx context.Context, domain, node, callID string) ([]CDRFlow, error) {
	query := r.db.WithContext(ctx).Model(&model.FlowRunStep{}).
		Where("domain = ? AND call_id = ?", domain, callID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.FlowRunStep
	if err := query.Order("started_at, seq, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow steps %s: %w", callID, err)
	}
	flows := make([]CDRFlow, 0, len(rows))
	for _, row := range rows {
		flows = append(flows, CDRFlow{
			Node:        row.Node,
			RunID:       row.RunID,
			FlowID:      row.FlowID,
			FlowVersion: row.FlowVersion,
			FlowNodeID:  row.NodeID,
			Seq:         row.Seq,
			Title:       row.Title,
			Runnable:    row.Runnable,
			Arguments:   row.Arguments,
			Result:      row.Result,
			Error:       row.Error,
			StartedAt:   row.StartedAt,
			EndedAt:     row.EndedAt,
		})
	}
	return flows, nil
}

func cdrCallFromModel(row model.CDRCall) CDRCall {
	return CDRCall{
		Node:                  row.Node,
		CallID:                row.CallID,
		Domain:                row.Domain,
		Direction:             row.Direction,
		Caller:                row.Caller,
		Callee:                row.Callee,
		CallerDeviceNumber:    row.CallerDeviceNumber,
		LastAgentUserID:       row.LastAgentUserID,
		LastAgentUsername:     row.LastAgentUsername,
		LastAgentDeviceNumber: row.LastAgentDeviceNumber,
		State:                 row.State,
		EndReason:             row.EndReason,
		StartedAt:             row.StartedAt,
		AnsweredAt:            derefTime(row.AnsweredAt),
		FirstAgentAnsweredAt:  derefTime(row.FirstAgentAnsweredAt),
		HangupAt:              derefTime(row.HangupAt),
		BillSeconds:           row.BillSeconds,
		AgentTalkSeconds:      row.AgentTalkSeconds,
		TransferCount:         row.TransferCount,
		HangupCause:           row.HangupCause,
		CreatedAt:             row.CreatedAt,
		UpdatedAt:             row.UpdatedAt,
	}
}
