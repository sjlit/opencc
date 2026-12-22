package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store/model"
)

// FlowRunRepository persists flow execution instances and node attempts.
type FlowRunRepository struct {
	db *gorm.DB
}

func (s *Store) FlowRuns() *FlowRunRepository {
	return &FlowRunRepository{db: s.db}
}

func flowRunFromModel(row model.FlowRun) *ivr.FlowRun {
	run := &ivr.FlowRun{
		ID:          row.ID,
		Domain:      row.Domain,
		Node:        row.Node,
		CallID:      row.CallID,
		LegID:       row.LegID,
		FlowID:      row.FlowID,
		FlowVersion: row.FlowVersion,
		Status:      ivr.RunStatus(row.Status),
		CurrentNode: row.CurrentNode,
		WaitKind:    row.WaitKind,
		WaitData:    row.WaitData,
		DeadlineAt:  row.DeadlineAt,
		Variables:   make(map[string]string),
		EndReason:   row.EndReason,
		DurationMs:  row.DurationMs,
		StartedAt:   row.StartedAt,
		UpdatedAt:   row.UpdatedAt,
		EndedAt:     row.EndedAt,
	}
	if row.Variables != "" {
		_ = json.Unmarshal([]byte(row.Variables), &run.Variables)
	}
	if row.Frames != "" {
		_ = json.Unmarshal([]byte(row.Frames), &run.Frames)
	}
	return run
}

func flowRunModel(run *ivr.FlowRun) (model.FlowRun, error) {
	variables, err := json.Marshal(run.Variables)
	if err != nil {
		return model.FlowRun{}, fmt.Errorf("encode flow run variables: %w", err)
	}
	frames, err := json.Marshal(run.Frames)
	if err != nil {
		return model.FlowRun{}, fmt.Errorf("encode flow run frames: %w", err)
	}
	return model.FlowRun{
		ID:          run.ID,
		Domain:      run.Domain,
		Node:        run.Node,
		CallID:      run.CallID,
		LegID:       run.LegID,
		FlowID:      run.FlowID,
		FlowVersion: run.FlowVersion,
		Status:      string(run.Status),
		CurrentNode: run.CurrentNode,
		WaitKind:    run.WaitKind,
		WaitData:    run.WaitData,
		DeadlineAt:  run.DeadlineAt,
		Variables:   string(variables),
		Frames:      string(frames),
		EndReason:   run.EndReason,
		DurationMs:  run.DurationMs,
		StartedAt:   run.StartedAt,
		UpdatedAt:   run.UpdatedAt,
		EndedAt:     run.EndedAt,
	}, nil
}

func (r *FlowRunRepository) CreateRun(ctx context.Context, run *ivr.FlowRun) error {
	row, err := flowRunModel(run)
	if err != nil {
		return err
	}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return fmt.Errorf("create flow run %s: %w", run.ID, err)
	}
	return nil
}

func (r *FlowRunRepository) UpdateRun(ctx context.Context, run *ivr.FlowRun) error {
	row, err := flowRunModel(run)
	if err != nil {
		return err
	}
	terminal := []string{
		string(ivr.RunHandedOff), string(ivr.RunCompleted), string(ivr.RunFallbackFailed),
		string(ivr.RunNoRoute), string(ivr.RunMaxSteps), string(ivr.RunCanceled),
		string(ivr.RunInterrupted),
	}
	result := r.db.WithContext(ctx).Model(&model.FlowRun{}).
		Where("id = ? AND updated_at <= ?", run.ID, row.UpdatedAt).
		Where("status NOT IN ?", terminal).
		Updates(map[string]any{
			"status":       row.Status,
			"current_node": row.CurrentNode,
			"wait_kind":    row.WaitKind,
			"wait_data":    row.WaitData,
			"deadline_at":  row.DeadlineAt,
			"variables":    row.Variables,
			"frames":       row.Frames,
			"end_reason":   run.EndReason,
			"duration_ms":  run.DurationMs,
			"updated_at":   row.UpdatedAt,
			"ended_at":     row.EndedAt,
		})
	if result.Error != nil {
		return fmt.Errorf("update flow run %s: %w", run.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		var count int64
		if err := r.db.WithContext(ctx).Model(&model.FlowRun{}).
			Where("id = ?", run.ID).Count(&count).Error; err != nil {
			return fmt.Errorf("check flow run %s: %w", run.ID, err)
		}
		if count == 0 {
			return ivr.ErrRunNotFound
		}
		return nil
	}
	return nil
}

func (r *FlowRunRepository) GetRun(ctx context.Context, id string) (*ivr.FlowRun, error) {
	var row model.FlowRun
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ivr.ErrRunNotFound
		}
		return nil, fmt.Errorf("get flow run %s: %w", id, err)
	}
	return flowRunFromModel(row), nil
}

func (r *FlowRunRepository) LoadActiveRun(ctx context.Context, node, callID string) (*ivr.FlowRun, error) {
	var row model.FlowRun
	err := r.db.WithContext(ctx).
		Where("node = ? AND call_id = ?", node, callID).
		Order("started_at DESC").
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ivr.ErrRunNotFound
		}
		return nil, fmt.Errorf("load flow run %s/%s: %w", node, callID, err)
	}
	return flowRunFromModel(row), nil
}

func flowRunQuery(db *gorm.DB, filter ivr.FlowRunFilter) *gorm.DB {
	query := db.Model(&model.FlowRun{})
	if filter.Domain != "" {
		query = query.Where("domain = ?", filter.Domain)
	}
	if filter.CallID != "" {
		query = query.Where("call_id = ?", filter.CallID)
	}
	if filter.FlowID != "" {
		query = query.Where("flow_id = ?", filter.FlowID)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", string(filter.Status))
	}
	if !filter.From.IsZero() {
		query = query.Where("started_at >= ?", filter.From)
	}
	if !filter.To.IsZero() {
		query = query.Where("started_at < ?", filter.To)
	}
	return query
}

func (r *FlowRunRepository) ListRuns(ctx context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	var rows []model.FlowRun
	if err := flowRunQuery(r.db.WithContext(ctx), filter).Order("started_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow runs: %w", err)
	}
	result := make([]ivr.FlowRun, 0, len(rows))
	for _, row := range rows {
		result = append(result, *flowRunFromModel(row))
	}
	return result, nil
}

func (r *FlowRunRepository) ListRunsPage(ctx context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, int64, error) {
	var total int64
	if err := flowRunQuery(r.db.WithContext(ctx), filter).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count flow runs: %w", err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.FlowRun
	if err := flowRunQuery(r.db.WithContext(ctx), filter).Order("started_at DESC, id DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list flow runs: %w", err)
	}
	result := make([]ivr.FlowRun, 0, len(rows))
	for _, row := range rows {
		result = append(result, *flowRunFromModel(row))
	}
	return result, total, nil
}

func (r *FlowRunRepository) AppendStep(ctx context.Context, step *ivr.FlowRunStep) error {
	row := model.FlowRunStep{
		ID:        step.ID,
		RunID:     step.RunID,
		Seq:       step.Seq,
		NodeID:    step.NodeID,
		Title:     step.Title,
		Runnable:  step.Runnable,
		Arguments: step.Arguments,
		Result:    step.Result,
		Error:     step.Error,
		StartedAt: step.StartedAt,
		EndedAt:   step.EndedAt,
	}
	if err := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return fmt.Errorf("append flow run step %s/%d: %w", step.RunID, step.Seq, err)
	}
	return nil
}

func (r *FlowRunRepository) ListSteps(ctx context.Context, runID string) ([]ivr.FlowRunStep, error) {
	var rows []model.FlowRunStep
	if err := r.db.WithContext(ctx).
		Where("run_id = ?", runID).
		Order("seq ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow run steps %s: %w", runID, err)
	}
	result := make([]ivr.FlowRunStep, 0, len(rows))
	for _, row := range rows {
		result = append(result, ivr.FlowRunStep{
			ID:        row.ID,
			RunID:     row.RunID,
			Seq:       row.Seq,
			NodeID:    row.NodeID,
			Title:     row.Title,
			Runnable:  row.Runnable,
			Arguments: row.Arguments,
			Result:    row.Result,
			Error:     row.Error,
			StartedAt: row.StartedAt,
			EndedAt:   row.EndedAt,
		})
	}
	return result, nil
}

func (r *FlowRunRepository) MarkInterrupted(ctx context.Context) error {
	now := time.Now()
	result := r.db.WithContext(ctx).Model(&model.FlowRun{}).
		Where("status IN ?", []string{string(ivr.RunRunning), string(ivr.RunWaiting)}).
		Updates(map[string]any{
			"status":     string(ivr.RunInterrupted),
			"end_reason": "process_restart",
			"updated_at": now,
			"ended_at":   now,
		})
	if result.Error != nil {
		return fmt.Errorf("mark interrupted flow runs: %w", result.Error)
	}
	return nil
}

// Stats aggregates flow runs by flow/version/status.
func (r *FlowRunRepository) Stats(ctx context.Context, filter ivr.FlowRunStatFilter) ([]ivr.FlowRunStat, error) {
	query := r.db.WithContext(ctx).Model(&model.FlowRun{}).
		Select("flow_id, flow_version, status, COUNT(*) AS count, " +
			"COALESCE(AVG(duration_ms), 0) AS avg_duration_ms, " +
			"COALESCE(MAX(duration_ms), 0) AS max_duration_ms")
	if filter.Domain != "" {
		query = query.Where("domain = ?", filter.Domain)
	}
	if filter.FlowID != "" {
		query = query.Where("flow_id = ?", filter.FlowID)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", string(filter.Status))
	}
	if !filter.From.IsZero() {
		query = query.Where("started_at >= ?", filter.From)
	}
	if !filter.To.IsZero() {
		query = query.Where("started_at < ?", filter.To)
	}
	result := make([]ivr.FlowRunStat, 0)
	if err := query.Group("flow_id, flow_version, status").
		Order("flow_id, flow_version, status").
		Scan(&result).Error; err != nil {
		return nil, fmt.Errorf("stats flow runs: %w", err)
	}
	return result, nil
}

// PurgeBefore deletes finished runs (and their steps) ended before the cutoff.
func (r *FlowRunRepository) PurgeBefore(ctx context.Context, before time.Time) (int64, error) {
	var deleted int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		runs := tx.Model(&model.FlowRun{}).Select("id").
			Where("ended_at IS NOT NULL AND ended_at < ?", before)
		if err := tx.Where("run_id IN (?)", runs).Delete(&model.FlowRunStep{}).Error; err != nil {
			return fmt.Errorf("purge flow run steps: %w", err)
		}
		result := tx.Where("ended_at IS NOT NULL AND ended_at < ?", before).Delete(&model.FlowRun{})
		if result.Error != nil {
			return fmt.Errorf("purge flow runs: %w", result.Error)
		}
		deleted = result.RowsAffected
		return nil
	})
	return deleted, err
}
