package store

import (
	"context"
	"fmt"
	"time"

	"github.com/sjlit/opencc/internal/flow"
)

func (r *clickhouseCDRBackend) ListFlowSteps(ctx context.Context, runID string) ([]flow.FlowRunStep, error) {
	var rows []chFlowStepRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM flow_run_steps FINAL WHERE run_id = ? ORDER BY seq ASC, id ASC", runID,
	).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow run steps %s: %w", runID, err)
	}
	result := make([]flow.FlowRunStep, 0, len(rows))
	for _, row := range rows {
		result = append(result, flow.FlowRunStep{
			ID: row.ID, RunID: row.RunID, Seq: int(row.Seq), NodeID: row.NodeID,
			Title: row.Title, Runnable: row.Runnable, Arguments: row.Arguments,
			Result: row.Result, Error: row.Error,
			StartedAt: chParseTime(row.StartedAt, r.loc), EndedAt: chParseTime(row.EndedAt, r.loc),
		})
	}
	return result, nil
}

func (r *clickhouseCDRBackend) PurgeFlowStepsBefore(context.Context, time.Time) (int64, error) {
	// ClickHouse flow steps follow the shared monthly partition-retention
	// policy in clickhouse.DropExpiredPartitions.
	return 0, nil
}

func (r *clickhouseCDRBackend) PurgeCDRBefore(context.Context, time.Time, int, string) (int64, error) {
	// ClickHouse facts are expired by dropping whole call_month partitions so
	// call rows and their children disappear together.
	return 0, nil
}
