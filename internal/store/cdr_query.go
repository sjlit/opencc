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
// seconds forming a half-open range [From, To).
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
	From                  int64
	To                    int64
	Limit                 int
	Offset                int
}

type CDRCall struct {
	Node                    string
	CallID                  string
	Domain                  string
	Direction               string
	Caller                  string
	Callee                  string
	CallerDeviceNumber      string
	LastAgentUserID         uint64
	LastAgentUsername       string
	LastAgentDeviceNumber   string
	LastQueueName           string
	State                   string
	EndReason               string
	StartedEpoch            int64
	AnsweredEpoch           int64
	FirstAgentAnsweredEpoch int64
	HangupEpoch             int64
	BillSeconds             int64
	AgentTalkSeconds        int64
	QueueWaitSeconds        int64
	TransferCount           int
	HangupCause             string
	CreatedAt               time.Time
	UpdatedAt               time.Time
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
	StartedEpoch   int64
	AnsweredEpoch  int64
	BridgedEpoch   int64
	HangupEpoch    int64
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
	From         int64
	To           int64
	Limit        int
	Offset       int
}

type CDRQueueAttempt struct {
	ID                        string
	Domain                    string
	Node                      string
	CallID                    string
	QueueName                 string
	EnqueuedEpoch             int64
	DequeuedEpoch             int64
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
	Node         string
	RunID        string
	FlowID       string
	FlowVersion  int
	FlowNodeID   string
	Title        string
	Runnable     string
	Arguments    string
	Result       string
	Error        string
	StartedEpoch int64
	EndedEpoch   int64
	CreatedAt    time.Time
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
		Order("started_epoch DESC, id DESC").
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
		Node          string
		CallID        string
		QueueName     string
		EnqueuedEpoch int64
		WaitSeconds   int64
	}
	var rows []row
	if err := r.db.WithContext(ctx).
		Model(&model.CDRQueueAttempt{}).
		Select("node, call_id, queue_name, enqueued_epoch, wait_seconds").
		Where("domain = ? AND finished = ? AND call_id IN ?",
			normalizeFlowDomain(domain), true, ids).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("load cdr queue summaries: %w", err)
	}
	totals := make(map[string]int64, len(rows))
	lastQueue := make(map[string]string, len(rows))
	lastEpoch := make(map[string]int64, len(rows))
	for _, item := range rows {
		key := item.Node + "\x00" + item.CallID
		totals[key] += item.WaitSeconds
		if item.EnqueuedEpoch >= lastEpoch[key] {
			lastEpoch[key] = item.EnqueuedEpoch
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
	if filter.From > 0 {
		query = query.Where("started_epoch >= ?", filter.From)
	}
	if filter.To > 0 {
		query = query.Where("started_epoch < ?", filter.To)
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
	var lastEnqueue int64
	for _, attempt := range detail.QueueAttempts {
		queueWait += attempt.WaitSeconds
		if attempt.EnqueuedEpoch >= lastEnqueue {
			lastEnqueue = attempt.EnqueuedEpoch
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
		Order("enqueued_epoch DESC, id DESC").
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
	if filter.From > 0 {
		query = query.Where("enqueued_epoch >= ?", filter.From)
	}
	if filter.To > 0 {
		query = query.Where("enqueued_epoch < ?", filter.To)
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
		EnqueuedEpoch:             row.EnqueuedEpoch,
		DequeuedEpoch:             row.DequeuedEpoch,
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
	if err := query.Order("started_epoch, id").Find(&rows).Error; err != nil {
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
			StartedEpoch:   row.StartedEpoch,
			AnsweredEpoch:  row.AnsweredEpoch,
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
	domain, node, callID string,
) ([]CDRQueueAttempt, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Where("domain = ? AND call_id = ?", domain, callID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRQueueAttempt
	if err := query.Order("enqueued_epoch, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr queue attempts %s: %w", callID, err)
	}
	attempts := make([]CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, cdrQueueAttemptFromModel(row))
	}
	return attempts, nil
}

func (r *CDRRepository) listFlows(ctx context.Context, domain, node, callID string) ([]CDRFlow, error) {
	query := r.db.WithContext(ctx).Model(&model.CDRFlow{}).
		Where("domain = ? AND call_id = ?", domain, callID)
	if node != "" {
		query = query.Where("node = ?", node)
	}
	var rows []model.CDRFlow
	if err := query.Order("started_epoch, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr flows %s: %w", callID, err)
	}
	flows := make([]CDRFlow, 0, len(rows))
	for _, row := range rows {
		flows = append(flows, CDRFlow{
			Node:         row.Node,
			RunID:        row.RunID,
			FlowID:       row.FlowID,
			FlowVersion:  row.FlowVersion,
			FlowNodeID:   row.FlowNodeID,
			Title:        row.Title,
			Runnable:     row.Runnable,
			Arguments:    row.Arguments,
			Result:       row.Result,
			Error:        row.Error,
			StartedEpoch: row.StartedEpoch,
			EndedEpoch:   row.EndedEpoch,
			CreatedAt:    row.CreatedAt,
		})
	}
	return flows, nil
}

func cdrCallFromModel(row model.CDRCall) CDRCall {
	return CDRCall{
		Node:                    row.Node,
		CallID:                  row.CallID,
		Domain:                  row.Domain,
		Direction:               row.Direction,
		Caller:                  row.Caller,
		Callee:                  row.Callee,
		CallerDeviceNumber:      row.CallerDeviceNumber,
		LastAgentUserID:         row.LastAgentUserID,
		LastAgentUsername:       row.LastAgentUsername,
		LastAgentDeviceNumber:   row.LastAgentDeviceNumber,
		LastQueueName:           row.LastQueueName,
		State:                   row.State,
		EndReason:               row.EndReason,
		StartedEpoch:            row.StartedEpoch,
		AnsweredEpoch:           row.AnsweredEpoch,
		FirstAgentAnsweredEpoch: row.FirstAgentAnsweredEpoch,
		HangupEpoch:             row.HangupEpoch,
		BillSeconds:             row.BillSeconds,
		AgentTalkSeconds:        row.AgentTalkSeconds,
		QueueWaitSeconds:        row.QueueWaitSeconds,
		TransferCount:           row.TransferCount,
		HangupCause:             row.HangupCause,
		CreatedAt:               row.CreatedAt,
		UpdatedAt:               row.UpdatedAt,
	}
}
