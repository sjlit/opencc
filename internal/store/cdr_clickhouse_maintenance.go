package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

const maintenanceLookback = 30 * 24 * time.Hour

func chActiveStatesClause(prefix string) (string, []any) {
	placeholders := make([]string, 0, len(activeCDRStates))
	args := make([]any, 0, len(activeCDRStates))
	for i, state := range activeCDRStates {
		placeholders = append(placeholders, "?")
		args = append(args, state)
		_ = i
	}
	return "state IN (" + strings.Join(placeholders, ", ") + ")", args
}

func isActiveCDRState(state string) bool {
	for _, active := range activeCDRStates {
		if state == active {
			return true
		}
	}
	return false
}

func (r *clickhouseCDRBackend) ListStaleCalls(ctx context.Context, before time.Time, limit int) ([]cdr.StaleCall, error) {
	if limit <= 0 {
		limit = 500
	}
	now := timebase.Now()
	stateClause, stateArgs := chActiveStatesClause("st")
	where := stateClause
	args := append([]any{}, stateArgs...)
	if cond, timeArgs := chTimeCondition("started_at", now.Add(-maintenanceLookback), before); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	var rows []struct {
		Node      string    `gorm:"column:node"`
		CallID    string    `gorm:"column:call_id"`
		StartedAt time.Time `gorm:"column:started_at"`
	}
	sql := fmt.Sprintf("SELECT node, call_id, started_at FROM cdr_calls FINAL WHERE %s ORDER BY started_at LIMIT %d", where, limit)
	if err := r.ch.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list stale cdr calls: %w", err)
	}
	result := make([]cdr.StaleCall, 0, len(rows))
	for _, row := range rows {
		result = append(result, cdr.StaleCall{
			Node: row.Node, CallID: row.CallID, StartedAt: chParseTime(row.StartedAt, r.loc),
		})
	}
	return result, nil
}

func (r *clickhouseCDRBackend) MarkStaleQueueAttempts(ctx context.Context, before, at time.Time) (int64, error) {
	if at.IsZero() {
		at = timebase.Now()
	}
	now := timebase.Now()
	if before.IsZero() {
		before = now
	}
	where := "finished = 0"
	args := []any{}
	if cond, timeArgs := chTimeCondition("enqueued_at", now.Add(-maintenanceLookback), before); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	// First learn the affected call keys, take the same per-call locks as
	// UpsertQueueAttempts, then re-read latest rows so a concurrent final
	// attempt cannot be overwritten by the janitor.
	type staleRef struct {
		ID     string `gorm:"column:id"`
		Node   string `gorm:"column:node"`
		CallID string `gorm:"column:call_id"`
	}
	var refs []staleRef
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT id, node, call_id FROM cdr_queue_attempts FINAL WHERE "+where, args...,
	).Scan(&refs).Error; err != nil {
		return 0, fmt.Errorf("list stale cdr queue attempts: %w", err)
	}
	if len(refs) == 0 {
		return 0, nil
	}
	keys := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.Node != "" && ref.CallID != "" {
			keys = append(keys, ref.Node+"\x00"+ref.CallID)
		}
	}
	unlock := r.locks.lock(keys)
	defer unlock()
	var rows []chQueueAttemptRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM cdr_queue_attempts FINAL WHERE "+where, args...,
	).Scan(&rows).Error; err != nil {
		return 0, fmt.Errorf("list stale cdr queue attempts: %w", err)
	}
	marked := make([]model.CDRQueueAttempt, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		enqueued := chParseTime(row.EnqueuedAt, r.loc)
		wait := int64(0)
		if at.After(enqueued) {
			wait = int64(at.Sub(enqueued) / time.Second)
		}
		row.Result = "interrupted"
		row.Finished = 1
		row.DequeuedAt = chTime(at, r.loc)
		row.FinalizedAt = chTime(at, r.loc)
		row.WaitSeconds = wait
		row.UpdatedAt = chTime(at, r.loc)
		row.Version = chNextVersion(row.Version, true, at)
		marked = append(marked, model.CDRQueueAttempt{
			ID: row.ID, Domain: normalizeFlowDomain(row.Domain),
			EnqueuedAt: enqueued, Finished: true,
		})
	}
	if len(rows) > 0 {
		if err := chCreateRows(ctx, r.ch, rows); err != nil {
			return 0, fmt.Errorf("mark stale cdr queue attempts: %w", err)
		}
		if r.db != nil {
			if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				return markQueueAttemptsDirtyTx(tx, marked)
			}); err != nil {
				return 0, fmt.Errorf("mark stale queue report dirty: %w", err)
			}
		}
	}
	return int64(len(rows)), nil
}

func (r *clickhouseCDRBackend) loadLatestCall(ctx context.Context, node, callID string) (*chCallRow, error) {
	var row chCallRow
	result := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM cdr_calls FINAL WHERE node = ? AND call_id = ? ORDER BY version DESC LIMIT 1",
		node, callID,
	).Scan(&row)
	if result.Error != nil {
		return nil, fmt.Errorf("load cdr call %s: %w", callID, result.Error)
	}
	if row.CallID == "" {
		return nil, nil
	}
	return &row, nil
}

func (r *clickhouseCDRBackend) loadLatestLegs(ctx context.Context, domain, node, callID string, started, hangup time.Time) ([]chLegRow, error) {
	from, to := chCallBounds(started, hangup, r.loc)
	where := "domain = ? AND node = ? AND call_id = ?"
	args := []any{normalizeFlowDomain(domain), node, callID}
	if cond, timeArgs := chTimeCondition("started_at", from, to); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	var rows []chLegRow
	if err := r.ch.WithContext(ctx).Raw("SELECT * FROM cdr_legs FINAL WHERE "+where, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load cdr legs %s: %w", callID, err)
	}
	return rows, nil
}

func (r *clickhouseCDRBackend) MarkCallInterrupted(
	ctx context.Context, node, callID string, at time.Time, cause string,
) (bool, error) {
	if at.IsZero() {
		at = timebase.Now()
	}
	unlock := r.locks.lock([]string{node + "\x00" + callID})
	defer unlock()
	previous, err := r.loadLatestCall(ctx, node, callID)
	if err != nil {
		return false, err
	}
	if previous == nil || !isActiveCDRState(previous.State) {
		return false, nil
	}
	started := chParseTime(previous.StartedAt, r.loc)
	hangup := chParseTime(previous.HangupAt, r.loc)
	legs, err := r.loadLatestLegs(ctx, previous.Domain, node, callID, started, hangup)
	if err != nil {
		return false, err
	}
	updatedLegs := make([]chLegRow, 0, len(legs))
	for i := range legs {
		leg := legs[i]
		if parsed := chParseTime(leg.HangupAt, r.loc); !parsed.IsZero() {
			continue
		}
		leg.State = "ended"
		leg.HangupAt = chTime(at, r.loc)
		leg.HangupCause = cause
		leg.UpdatedAt = chTime(at, r.loc)
		leg.Version = chNextVersion(leg.Version, true, at)
		updatedLegs = append(updatedLegs, leg)
	}
	if len(updatedLegs) > 0 {
		if err := chCreateRows(ctx, r.ch, updatedLegs); err != nil {
			return false, fmt.Errorf("mark stale cdr legs %s: %w", callID, err)
		}
	}
	previous.State = "ended"
	previous.EndReason = "interrupted"
	previous.HangupAt = chTime(at, r.loc)
	previous.FinalizedAt = chTime(at, r.loc)
	previous.HangupCause = cause
	previous.UpdatedAt = chTime(at, r.loc)
	previous.Version = chNextVersion(previous.Version, true, at)
	if err := r.ch.WithContext(ctx).Create(previous).Error; err != nil {
		return false, fmt.Errorf("mark stale cdr call %s: %w", callID, err)
	}
	if r.db != nil {
		call := previous.toCDRCall(r.loc)
		legRecords := make([]cdr.LegRecord, 0, len(legs))
		for _, leg := range legs {
			converted := leg.toCDRLeg(r.loc)
			legRecords = append(legRecords, cdr.LegRecord{
				Node: converted.Node, CallID: converted.CallID, LegID: converted.LegID,
				Domain: converted.Domain, DeviceNumber: converted.DeviceNumber, UserID: converted.UserID,
				LegRole: converted.LegRole, TrunkName: converted.TrunkName, GatewayName: converted.GatewayName,
				Direction: converted.Direction, State: converted.State, QueueAttemptID: converted.QueueAttemptID,
				QueueName: converted.QueueName, RecordingID: converted.RecordingID, Primary: converted.Primary,
				StartedAt: converted.StartedAt, AnsweredAt: converted.AnsweredAt, BridgedAt: converted.BridgedAt,
				HangupAt: converted.HangupAt, BillSeconds: converted.BillSeconds, HangupCause: converted.HangupCause,
			})
		}
		record := cdr.Record{
			Call: cdr.CallRecord{
				Node: call.Node, CallID: call.CallID, Domain: call.Domain, Direction: call.Direction,
				Caller: call.Caller, Callee: call.Callee, CallerDeviceNumber: call.CallerDeviceNumber,
				LastAgentUserID: call.LastAgentUserID, LastAgentUsername: call.LastAgentUsername,
				LastAgentDeviceNumber: call.LastAgentDeviceNumber, State: call.State, EndReason: call.EndReason,
				StartedAt: call.StartedAt, AnsweredAt: call.AnsweredAt, FirstAgentAnsweredAt: call.FirstAgentAnsweredAt,
				HangupAt: call.HangupAt, BillSeconds: call.BillSeconds, AgentTalkSeconds: call.AgentTalkSeconds,
				TransferCount: call.TransferCount, HangupCause: call.HangupCause,
			},
			Legs:  legRecords,
			Final: true,
		}
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return markCDRRecordsDirtyTx(tx, []cdr.Record{record})
		}); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (r *clickhouseCDRBackend) MarkStartupInterrupted(ctx context.Context, at time.Time) (int64, error) {
	if at.IsZero() {
		at = timebase.Now()
	}
	now := timebase.Now()
	stateClause, stateArgs := chActiveStatesClause("ss")
	where := stateClause
	args := append([]any{}, stateArgs...)
	if cond, timeArgs := chTimeCondition("started_at", now.Add(-maintenanceLookback), at.Add(time.Second)); cond != "" {
		where += " AND " + cond
		args = append(args, timeArgs...)
	}
	var refs []struct {
		Node   string `gorm:"column:node"`
		CallID string `gorm:"column:call_id"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT node, call_id FROM cdr_calls FINAL WHERE "+where, args...,
	).Scan(&refs).Error; err != nil {
		return 0, fmt.Errorf("list startup cdr calls: %w", err)
	}
	total := int64(0)
	for _, ref := range refs {
		marked, err := r.MarkCallInterrupted(ctx, ref.Node, ref.CallID, at, "PROCESS_RESTART")
		if err != nil {
			return total, err
		}
		if marked {
			total++
		}
	}
	attempts, err := r.MarkStaleQueueAttempts(ctx, at.Add(time.Second), at)
	if err != nil {
		return total, err
	}
	return total + attempts, nil
}

func (r *clickhouseCDRBackend) ListFlowSteps(ctx context.Context, runID string) ([]ivr.FlowRunStep, error) {
	var rows []chFlowStepRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM flow_run_steps FINAL WHERE run_id = ? ORDER BY seq ASC, id ASC", runID,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow run steps %s: %w", runID, err)
	}
	result := make([]ivr.FlowRunStep, 0, len(rows))
	for _, row := range rows {
		result = append(result, ivr.FlowRunStep{
			ID: row.ID, RunID: row.RunID, Seq: int(row.Seq), NodeID: row.NodeID,
			Title: row.Title, Runnable: row.Runnable, Arguments: row.Arguments,
			Result: row.Result, Error: row.Error,
			StartedAt: chParseTime(row.StartedAt, r.loc), EndedAt: chParseTime(row.EndedAt, r.loc),
		})
	}
	return result, nil
}

func (r *clickhouseCDRBackend) PurgeFlowStepsBefore(context.Context, time.Time) (int64, error) {
	// ClickHouse flow steps are retained for the full partition-retention
	// window; purging the short-lived MySQL flow_runs summary does not remove
	// the historical step facts.
	return 0, nil
}

func (r *clickhouseCDRBackend) PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error) {
	if cutoff.IsZero() {
		return 0, nil
	}
	if r.loc == nil {
		r.loc = time.Local
	}
	cutoffLiteral := cutoff.In(r.loc).Format("2006-01-02 15:04:05.000000")
	nodeClause := ""
	if node != "" {
		nodeClause = " AND node = '" + strings.ReplaceAll(node, "'", "''") + "'"
	}
	for _, item := range []struct {
		table  string
		column string
	}{
		{"flow_run_steps", "started_at"},
		{"cdr_queue_attempts", "enqueued_at"},
		{"cdr_legs", "started_at"},
		{"cdr_calls", "started_at"},
	} {
		sql := fmt.Sprintf("ALTER TABLE %s DELETE WHERE %s < toDateTime64('%s', 6, '%s')%s",
			qualifiedClickHouseTable(r.database, item.table), item.column, cutoffLiteral, r.loc.String(), nodeClause)
		if err := r.ch.WithContext(ctx).Exec(sql).Error; err != nil {
			return 0, fmt.Errorf("purge clickhouse %s: %w", item.table, err)
		}
	}
	return 0, nil
}

func qualifiedClickHouseTable(database, table string) string {
	return `"` + strings.ReplaceAll(database, `"`, `""`) + `"."` + table + `"`
}
