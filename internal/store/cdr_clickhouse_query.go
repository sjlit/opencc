package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/timebase"
)

func (r *clickhouseCDRBackend) chCallFilterSQL(
	ctx context.Context,
	filter CDRCallFilter,
) (string, []any, error) {
	parts := []string{"domain = ?"}
	args := []any{normalizeFlowDomain(filter.Domain)}
	if value := strings.TrimSpace(filter.Node); value != "" {
		parts = append(parts, "node = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Caller); value != "" {
		parts = append(parts, "caller = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Callee); value != "" {
		parts = append(parts, "callee = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.CallerDeviceNumber); value != "" {
		parts = append(parts, "caller_device_number = ?")
		args = append(args, value)
	}
	if filter.LastAgentUserID != 0 {
		parts = append(parts, "last_agent_user_id = ?")
		args = append(args, filter.LastAgentUserID)
	}
	if value := strings.TrimSpace(filter.LastAgentDeviceNumber); value != "" {
		parts = append(parts, "last_agent_device_number = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.State); value != "" {
		parts = append(parts, "state = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.EndReason); value != "" {
		parts = append(parts, "end_reason = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Direction); value != "" {
		parts = append(parts, "direction = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.DispositionCode); value != "" {
		// Filter against the local annotation table so the query never leaves
		// ClickHouse or builds an unbounded OR list from the primary DB.
		parts = append(parts, "(node, call_id) IN (SELECT node, call_id FROM cdr_call_annotations FINAL WHERE domain = ? AND code = ?)")
		args = append(args, normalizeFlowDomain(filter.Domain), value)
	}
	if cond, timeArgs := chTimeCondition("started_at", filter.From, filter.To); cond != "" {
		parts = append(parts, cond)
		args = append(args, timeArgs...)
	}
	if !filter.From.IsZero() {
		parts = append(parts, "call_month >= ?")
		args = append(args, uint32(timebase.MonthKey(filter.From)))
	}
	if !filter.To.IsZero() {
		parts = append(parts, "call_month <= ?")
		args = append(args, uint32(timebase.MonthKey(filter.To.Add(-time.Nanosecond))))
	}
	return strings.Join(parts, " AND "), args, nil
}

func (r *clickhouseCDRBackend) ListCalls(ctx context.Context, filter CDRCallFilter) ([]CDRCall, int64, error) {
	where, args, err := r.chCallFilterSQL(ctx, filter)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT count() AS total FROM cdr_calls FINAL WHERE "+where, args...,
	).Row().Scan(&total); err != nil {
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
	sql := fmt.Sprintf(
		"SELECT * FROM cdr_calls FINAL WHERE %s ORDER BY started_at DESC, call_id DESC LIMIT %d OFFSET %d",
		where, limit, offset)
	var rows []chCallRow
	if err := r.ch.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list cdr calls: %w", err)
	}
	calls := make([]CDRCall, 0, len(rows))
	for _, row := range rows {
		calls = append(calls, row.toCDRCall(r.loc))
	}
	if err := r.populateQueueWaits(ctx, filter.Domain, calls); err != nil {
		return nil, 0, err
	}
	if err := r.populateDispositions(ctx, filter.Domain, calls); err != nil {
		return nil, 0, err
	}
	return calls, total, nil
}

func (r *clickhouseCDRBackend) populateDispositions(ctx context.Context, domain string, calls []CDRCall) error {
	if len(calls) == 0 || r.db == nil {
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

func (r *clickhouseCDRBackend) populateQueueWaits(ctx context.Context, domain string, calls []CDRCall) error {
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
	var rows []struct {
		Node        string    `gorm:"column:node"`
		CallID      string    `gorm:"column:call_id"`
		QueueName   string    `gorm:"column:queue_name"`
		EnqueuedAt  time.Time `gorm:"column:enqueued_at"`
		WaitSeconds int64     `gorm:"column:wait_seconds"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT node, call_id, queue_name, enqueued_at, wait_seconds FROM cdr_queue_attempts FINAL "+
			"WHERE domain = ? AND finished = 1 AND call_id IN ?",
		normalizeFlowDomain(domain), ids,
	).Scan(&rows).Error; err != nil {
		return fmt.Errorf("load cdr queue summaries: %w", err)
	}
	totals := make(map[string]int64, len(rows))
	lastQueue := make(map[string]string, len(rows))
	lastAt := make(map[string]time.Time, len(rows))
	for _, item := range rows {
		key := item.Node + "\x00" + item.CallID
		enqueued := chParseTime(item.EnqueuedAt, r.loc)
		totals[key] += item.WaitSeconds
		if !enqueued.Before(lastAt[key]) {
			lastAt[key] = enqueued
			lastQueue[key] = item.QueueName
		}
	}
	for i := range calls {
		key := calls[i].Node + "\x00" + calls[i].CallID
		calls[i].QueueWaitSeconds = totals[key]
		calls[i].LastQueueName = lastQueue[key]
	}
	return nil
}

func (r *clickhouseCDRBackend) GetCall(ctx context.Context, domain, node, callID string) (*CDRCallDetail, error) {
	domain = normalizeFlowDomain(domain)
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return nil, ErrCDRNotFound
	}
	where := "domain = ? AND call_id = ?"
	args := []any{domain, callID}
	if node = strings.TrimSpace(node); node != "" {
		where += " AND node = ?"
		args = append(args, node)
	}
	var rows []chCallRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM cdr_calls FINAL WHERE "+where+" ORDER BY started_at DESC LIMIT 2", args...,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("get cdr call %s: %w", callID, err)
	}
	switch len(rows) {
	case 0:
		return nil, ErrCDRNotFound
	case 1:
	default:
		return nil, ErrCDRAmbiguous
	}
	call := rows[0].toCDRCall(r.loc)
	detail := &CDRCallDetail{Call: call}
	boundNode := call.Node
	from, to := chCallBounds(call.StartedAt, call.HangupAt, r.loc)
	var err error
	callMonth := rows[0].CallMonth
	if detail.Legs, err = r.listLegs(ctx, domain, boundNode, callID, callMonth, from, to); err != nil {
		return nil, err
	}
	if detail.QueueAttempts, err = r.listQueueAttempts(ctx, domain, boundNode, callID, callMonth, from, to); err != nil {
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
	if detail.Flows, err = r.listFlows(ctx, domain, boundNode, callID, callMonth, from, to); err != nil {
		return nil, err
	}
	if r.db != nil {
		disposition, err := (&DispositionRepository{db: r.db}).GetCallDisposition(ctx, domain, call.Node, callID)
		switch {
		case err == nil:
			detail.Call.Disposition = disposition
		case !errors.Is(err, ErrDispositionNotFound):
			return nil, err
		}
	}
	return detail, nil
}

func (r *clickhouseCDRBackend) ListQueueAttempts(
	ctx context.Context,
	filter CDRQueueAttemptFilter,
) ([]CDRQueueAttempt, int64, error) {
	parts := []string{"domain = ?"}
	args := []any{normalizeFlowDomain(filter.Domain)}
	if value := strings.TrimSpace(filter.Node); value != "" {
		parts = append(parts, "node = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.QueueName); value != "" {
		parts = append(parts, "queue_name = ?")
		args = append(args, value)
	}
	if filter.UserID != 0 {
		parts = append(parts, "answered_user_id = ?")
		args = append(args, filter.UserID)
	}
	if value := strings.TrimSpace(filter.DeviceNumber); value != "" {
		parts = append(parts, "answered_device_number = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Result); value != "" {
		parts = append(parts, "result = ?")
		args = append(args, value)
	}
	if cond, timeArgs := chTimeCondition("enqueued_at", filter.From, filter.To); cond != "" {
		parts = append(parts, cond)
		args = append(args, timeArgs...)
	}
	if !filter.From.IsZero() {
		parts = append(parts, "call_month >= ?")
		args = append(args, uint32(timebase.MonthKey(filter.From.Add(-r.reportLookback()))))
	}
	if !filter.To.IsZero() {
		parts = append(parts, "call_month <= ?")
		args = append(args, uint32(timebase.MonthKey(filter.To)))
	}
	where := strings.Join(parts, " AND ")
	var total int64
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT count() AS total FROM cdr_queue_attempts FINAL WHERE "+where, args...,
	).Row().Scan(&total); err != nil {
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
	sql := fmt.Sprintf(
		"SELECT * FROM cdr_queue_attempts FINAL WHERE %s ORDER BY enqueued_at DESC, id DESC LIMIT %d OFFSET %d",
		where, limit, offset)
	var rows []chQueueAttemptRow
	if err := r.ch.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list cdr queue attempts: %w", err)
	}
	attempts := make([]CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, row.toCDRQueueAttempt(r.loc))
	}
	return attempts, total, nil
}

func (r *clickhouseCDRBackend) listLegs(
	ctx context.Context, domain, node, callID string, callMonth uint32, from, to time.Time,
) ([]CDRLeg, error) {
	where := "domain = ? AND node = ? AND call_id = ? AND call_month = ?"
	args := []any{domain, node, callID, callMonth}
	if cond, timeArgs := chTimeCondition("started_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	var rows []chLegRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM cdr_legs FINAL WHERE "+where+" ORDER BY started_at, leg_id", args...,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr legs %s: %w", callID, err)
	}
	legs := make([]CDRLeg, 0, len(rows))
	for _, row := range rows {
		legs = append(legs, row.toCDRLeg(r.loc))
	}
	return legs, nil
}

func (r *clickhouseCDRBackend) listQueueAttempts(
	ctx context.Context, domain, node, callID string, callMonth uint32, from, to time.Time,
) ([]CDRQueueAttempt, error) {
	where := "domain = ? AND node = ? AND call_id = ? AND call_month = ?"
	args := []any{domain, node, callID, callMonth}
	if cond, timeArgs := chTimeCondition("enqueued_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	var rows []chQueueAttemptRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM cdr_queue_attempts FINAL WHERE "+where+" ORDER BY enqueued_at, id", args...,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr queue attempts %s: %w", callID, err)
	}
	attempts := make([]CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, row.toCDRQueueAttempt(r.loc))
	}
	return attempts, nil
}

func (r *clickhouseCDRBackend) listFlows(
	ctx context.Context, domain, node, callID string, callMonth uint32, from, to time.Time,
) ([]CDRFlow, error) {
	where := "domain = ? AND node = ? AND call_id = ? AND call_month = ?"
	args := []any{domain, node, callID, callMonth}
	if cond, timeArgs := chTimeCondition("started_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	var rows []chFlowStepRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM flow_run_steps FINAL WHERE "+where+" ORDER BY started_at, seq, id", args...,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow steps %s: %w", callID, err)
	}
	flows := make([]CDRFlow, 0, len(rows))
	for _, row := range rows {
		flows = append(flows, CDRFlow{
			Node:        row.Node,
			RunID:       row.RunID,
			FlowID:      row.FlowID,
			FlowVersion: int(row.FlowVersion),
			FlowNodeID:  row.NodeID,
			Seq:         int(row.Seq),
			Title:       row.Title,
			Runnable:    row.Runnable,
			Arguments:   row.Arguments,
			Result:      row.Result,
			Error:       row.Error,
			StartedAt:   chParseTime(row.StartedAt, r.loc),
			EndedAt:     chParseTime(row.EndedAt, r.loc),
		})
	}
	return flows, nil
}

func (r *clickhouseCDRBackend) ForEachCallRow(
	ctx context.Context, domain string, from, to time.Time, fn func(reports.CallRow) error,
) error {
	where := "domain = ?"
	args := []any{normalizeFlowDomain(domain)}
	if cond, timeArgs := chTimeCondition("started_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	if !from.IsZero() {
		where += " AND call_month >= ?"
		args = append(args, uint32(timebase.MonthKey(from)))
	}
	if !to.IsZero() {
		where += " AND call_month <= ?"
		args = append(args, uint32(timebase.MonthKey(to.Add(-time.Nanosecond))))
	}
	var rows []struct {
		StartedAt            time.Time `gorm:"column:started_at"`
		Direction            string    `gorm:"column:direction"`
		AnsweredAt           time.Time `gorm:"column:answered_at"`
		FirstAgentAnsweredAt time.Time `gorm:"column:first_agent_answered_at"`
		BillSeconds          int64     `gorm:"column:bill_seconds"`
		AgentTalkSeconds     int64     `gorm:"column:agent_talk_seconds"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT started_at, direction, answered_at, first_agent_answered_at, bill_seconds, agent_talk_seconds "+
			"FROM cdr_calls FINAL WHERE "+where+" ORDER BY started_at, call_id", args...,
	).Scan(&rows).Error; err != nil {
		return fmt.Errorf("report call rows: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.CallRow{
			StartedAt:            chParseTime(row.StartedAt, r.loc),
			Direction:            row.Direction,
			AnsweredAt:           chParseTime(row.AnsweredAt, r.loc),
			FirstAgentAnsweredAt: chParseTime(row.FirstAgentAnsweredAt, r.loc),
			BillSeconds:          row.BillSeconds,
			AgentTalkSeconds:     row.AgentTalkSeconds,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *clickhouseCDRBackend) ForEachQueueAttemptRow(
	ctx context.Context, domain string, from, to time.Time, queueName string,
	fn func(reports.QueueAttemptRow) error,
) error {
	where := "domain = ?"
	args := []any{normalizeFlowDomain(domain)}
	if cond, timeArgs := chTimeCondition("enqueued_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	if !from.IsZero() {
		where += " AND call_month >= ?"
		args = append(args, uint32(timebase.MonthKey(from.Add(-r.reportLookback()))))
	}
	if !to.IsZero() {
		where += " AND call_month <= ?"
		args = append(args, uint32(timebase.MonthKey(to)))
	}
	if queueName != "" {
		where += " AND queue_name = ?"
		args = append(args, queueName)
	}
	var rows []struct {
		QueueName                 string    `gorm:"column:queue_name"`
		EnqueuedAt                time.Time `gorm:"column:enqueued_at"`
		WaitSeconds               int64     `gorm:"column:wait_seconds"`
		ServiceLevelTargetSeconds int64     `gorm:"column:service_level_target_seconds"`
		Result                    string    `gorm:"column:result"`
		Finished                  uint8     `gorm:"column:finished"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT queue_name, enqueued_at, wait_seconds, service_level_target_seconds, result, finished "+
			"FROM cdr_queue_attempts FINAL WHERE "+where+" ORDER BY enqueued_at, id", args...,
	).Scan(&rows).Error; err != nil {
		return fmt.Errorf("report queue attempt rows: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.QueueAttemptRow{
			QueueName:                 row.QueueName,
			EnqueuedAt:                chParseTime(row.EnqueuedAt, r.loc),
			WaitSeconds:               row.WaitSeconds,
			ServiceLevelTargetSeconds: row.ServiceLevelTargetSeconds,
			Result:                    row.Result,
			Finished:                  row.Finished != 0,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *clickhouseCDRBackend) ForEachAgentLegRow(
	ctx context.Context, domain string, from, to time.Time, userID uint64,
	fn func(reports.AgentLegRow) error,
) error {
	where := "domain = ? AND leg_role = 'agent' AND user_id > 0"
	args := []any{normalizeFlowDomain(domain)}
	if cond, timeArgs := chTimeCondition("started_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	if !from.IsZero() {
		where += " AND call_month >= ?"
		args = append(args, uint32(timebase.MonthKey(from.Add(-r.reportLookback()))))
	}
	if !to.IsZero() {
		where += " AND call_month <= ?"
		args = append(args, uint32(timebase.MonthKey(to)))
	}
	if userID > 0 {
		where += " AND user_id = ?"
		args = append(args, userID)
	}
	var rows []struct {
		UserID         uint64    `gorm:"column:user_id"`
		CallID         string    `gorm:"column:call_id"`
		DeviceNumber   string    `gorm:"column:device_number"`
		QueueAttemptID string    `gorm:"column:queue_attempt_id"`
		QueueName      string    `gorm:"column:queue_name"`
		StartedAt      time.Time `gorm:"column:started_at"`
		AnsweredAt     time.Time `gorm:"column:answered_at"`
		BillSeconds    int64     `gorm:"column:bill_seconds"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT user_id, call_id, device_number, queue_attempt_id, queue_name, started_at, answered_at, bill_seconds "+
			"FROM cdr_legs FINAL WHERE "+where+" ORDER BY started_at, leg_id", args...,
	).Scan(&rows).Error; err != nil {
		return fmt.Errorf("report agent leg rows: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.AgentLegRow{
			UserID:         row.UserID,
			CallID:         row.CallID,
			DeviceNumber:   row.DeviceNumber,
			QueueAttemptID: row.QueueAttemptID,
			QueueName:      row.QueueName,
			StartedAt:      chParseTime(row.StartedAt, r.loc),
			AnsweredAt:     chParseTime(row.AnsweredAt, r.loc),
			BillSeconds:    row.BillSeconds,
		}); err != nil {
			return err
		}
	}
	return nil
}

var _ = gorm.ErrRecordNotFound
var _ = timebase.Now
