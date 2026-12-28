package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/store/model"
)

// FlowRunRepository persists flow run summaries in the primary database;
// node execution facts live in the configured CDR backend (SQL or ClickHouse).
type FlowRunRepository struct {
	db      *gorm.DB
	backend CDRFlowStepStore
}

func (s *Store) FlowRuns() *FlowRunRepository {
	return &FlowRunRepository{db: s.db, backend: s.CDR()}
}

func flowRunFromModel(row model.FlowRun) *flow.FlowRun {
	run := &flow.FlowRun{
		ID:          row.ID,
		Domain:      row.Domain,
		Node:        row.Node,
		CallID:      row.CallID,
		LegID:       row.LegID,
		FlowID:      row.FlowID,
		FlowVersion: row.FlowVersion,
		Status:      flow.RunStatus(row.Status),
		CurrentNode: row.CurrentNode,
		EndReason:   row.EndReason,
		DurationMs:  row.DurationMs,
		StartedAt:   row.StartedAt,
		UpdatedAt:   row.UpdatedAt,
		EndedAt:     row.EndedAt,
	}
	return run
}

func flowRunModel(run *flow.FlowRun) model.FlowRun {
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
		EndReason:   run.EndReason,
		DurationMs:  run.DurationMs,
		StartedAt:   run.StartedAt,
		UpdatedAt:   run.UpdatedAt,
		EndedAt:     run.EndedAt,
	}
}

func (r *FlowRunRepository) CreateRun(ctx context.Context, run *flow.FlowRun) error {
	row := flowRunModel(run)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return fmt.Errorf("create flow run %s: %w", run.ID, err)
	}
	return nil
}

func (r *FlowRunRepository) UpdateRun(ctx context.Context, run *flow.FlowRun) error {
	row := flowRunModel(run)
	terminal := []string{
		string(flow.RunHandedOff), string(flow.RunCompleted), string(flow.RunFallbackFailed),
		string(flow.RunNoRoute), string(flow.RunMaxSteps), string(flow.RunCanceled),
		string(flow.RunInterrupted),
	}
	query := r.db.WithContext(ctx).Model(&model.FlowRun{}).Where("id = ?", run.ID)
	if run.Status != flow.RunInterrupted && run.Status.IsTerminal() {
		// A terminal summary replayed from the spool may supersede the
		// interrupted marker written during process startup.
		query = query.Where("((updated_at <= ? AND status NOT IN ?) OR status = ?)",
			row.UpdatedAt, terminal, string(flow.RunInterrupted))
	} else {
		query = query.Where("updated_at <= ? AND status NOT IN ?", row.UpdatedAt, terminal)
	}
	result := query.
		Updates(map[string]any{
			"status":       row.Status,
			"current_node": row.CurrentNode,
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
			return flow.ErrRunNotFound
		}
		return nil
	}
	return nil
}

func (r *FlowRunRepository) GetRun(ctx context.Context, id string) (*flow.FlowRun, error) {
	var row model.FlowRun
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, flow.ErrRunNotFound
		}
		return nil, fmt.Errorf("get flow run %s: %w", id, err)
	}
	return flowRunFromModel(row), nil
}

func flowRunQuery(db *gorm.DB, filter flow.FlowRunFilter) *gorm.DB {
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

func (r *FlowRunRepository) ListRuns(ctx context.Context, filter flow.FlowRunFilter) ([]flow.FlowRun, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	var rows []model.FlowRun
	if err := flowRunQuery(r.db.WithContext(ctx), filter).Order("started_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow runs: %w", err)
	}
	result := make([]flow.FlowRun, 0, len(rows))
	for _, row := range rows {
		result = append(result, *flowRunFromModel(row))
	}
	return result, nil
}

func (r *FlowRunRepository) ListRunsPage(ctx context.Context, filter flow.FlowRunFilter) ([]flow.FlowRun, int64, error) {
	var total int64
	if err := flowRunQuery(r.db.WithContext(ctx), filter).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count flow runs: %w", err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.FlowRun
	if err := flowRunQuery(r.db.WithContext(ctx), filter).Order("started_at DESC, id DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list flow runs: %w", err)
	}
	result := make([]flow.FlowRun, 0, len(rows))
	for _, row := range rows {
		result = append(result, *flowRunFromModel(row))
	}
	return result, total, nil
}

func (r *FlowRunRepository) ListSteps(ctx context.Context, runID string) ([]flow.FlowRunStep, error) {
	if r.backend == nil {
		return nil, fmt.Errorf("cdr backend is not configured")
	}
	return r.backend.ListFlowSteps(ctx, runID)
}

func (r *FlowRunRepository) MarkInterrupted(ctx context.Context) error {
	now := time.Now()
	result := r.db.WithContext(ctx).Model(&model.FlowRun{}).
		Where("status = ?", string(flow.RunRunning)).
		Updates(map[string]any{
			"status":     string(flow.RunInterrupted),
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
func (r *FlowRunRepository) Stats(ctx context.Context, filter flow.FlowRunStatFilter) ([]flow.FlowRunStat, error) {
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
	result := make([]flow.FlowRunStat, 0)
	if err := query.Group("flow_id, flow_version, status").
		Order("flow_id, flow_version, status").
		Scan(&result).Error; err != nil {
		return nil, fmt.Errorf("stats flow runs: %w", err)
	}
	return result, nil
}

// PurgeBefore removes finished run summaries from the primary database. Flow
// step facts are not removed here; they follow the CDR retention policy.
func (r *FlowRunRepository) PurgeBefore(ctx context.Context, before time.Time) (int64, error) {
	// flow_run_retention controls only the short-lived run summary table. Flow
	// step facts are retained with CDR facts and expire through the active
	// CDR backend's retention policy.
	result := r.db.WithContext(ctx).
		Where("ended_at IS NOT NULL AND ended_at < ?", before).
		Delete(&model.FlowRun{})
	if result.Error != nil {
		return 0, fmt.Errorf("purge flow runs: %w", result.Error)
	}
	return result.RowsAffected, nil
}
