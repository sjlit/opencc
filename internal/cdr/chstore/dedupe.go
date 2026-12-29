package chstore

import (
	"context"
	"strconv"
	"strings"
)

// ClickHouse ReplacingMergeTree can only resolve conflicts by the version
// column, so two rows with the same version (same timestamp) have no
// deterministic winner. Final facts are append-only and first-write-wins in
// the SQL backends, so before inserting a batch we filter out keys that are
// already present. Writes for overlapping calls are serialized by the
// process-local CDR locks, which makes the check-then-insert sequence atomic
// within one opencc process (the supported production shape).

func chTuplePlaceholders(rows, cols int) string {
	row := "(" + strings.TrimSuffix(strings.Repeat("?,", cols), ",") + ")"
	parts := make([]string, rows)
	for i := range parts {
		parts[i] = row
	}
	return strings.Join(parts, ",")
}

func chInPlaceholders(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "?"
	}
	return strings.Join(parts, ",")
}

func chUniqueMonths(months []uint32) ([]uint32, []any) {
	seen := make(map[uint32]struct{}, len(months))
	out := make([]uint32, 0, len(months))
	for _, month := range months {
		if _, ok := seen[month]; ok {
			continue
		}
		seen[month] = struct{}{}
		out = append(out, month)
	}
	args := make([]any, len(out))
	for i, month := range out {
		args[i] = month
	}
	return out, args
}

func (r *Backend) existingCallsFiltered(ctx context.Context, rows []chCallRow) ([]chCallRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	months, monthArgs := chUniqueMonths(func() []uint32 {
		out := make([]uint32, len(rows))
		for i, row := range rows {
			out[i] = row.CallMonth
		}
		return out
	}())
	args := append([]any{}, monthArgs...)
	for _, row := range rows {
		args = append(args, row.CallMonth, row.Node, row.CallID)
	}
	query := "SELECT call_month, node, call_id FROM cdr_calls WHERE call_month IN (" +
		chInPlaceholders(len(months)) + ") AND (call_month, node, call_id) IN (" +
		chTuplePlaceholders(len(rows), 3) + ")"
	var existing []struct {
		CallMonth uint32 `gorm:"column:call_month"`
		Node      string `gorm:"column:node"`
		CallID    string `gorm:"column:call_id"`
	}
	if err := r.ch.WithContext(ctx).Raw(query, args...).Scan(&existing).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		seen[chCallKey(row.CallMonth, row.Node, row.CallID)] = struct{}{}
	}
	out := rows[:0]
	for _, row := range rows {
		if _, ok := seen[chCallKey(row.CallMonth, row.Node, row.CallID)]; ok {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func (r *Backend) existingLegsFiltered(ctx context.Context, rows []chLegRow) ([]chLegRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	months, monthArgs := chUniqueMonths(func() []uint32 {
		out := make([]uint32, len(rows))
		for i, row := range rows {
			out[i] = row.CallMonth
		}
		return out
	}())
	args := append([]any{}, monthArgs...)
	for _, row := range rows {
		args = append(args, row.CallMonth, row.Node, row.LegID)
	}
	query := "SELECT call_month, node, leg_id FROM cdr_legs WHERE call_month IN (" +
		chInPlaceholders(len(months)) + ") AND (call_month, node, leg_id) IN (" +
		chTuplePlaceholders(len(rows), 3) + ")"
	var existing []struct {
		CallMonth uint32 `gorm:"column:call_month"`
		Node      string `gorm:"column:node"`
		LegID     string `gorm:"column:leg_id"`
	}
	if err := r.ch.WithContext(ctx).Raw(query, args...).Scan(&existing).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		seen[chLegKey(row.CallMonth, row.Node, row.LegID)] = struct{}{}
	}
	out := rows[:0]
	for _, row := range rows {
		if _, ok := seen[chLegKey(row.CallMonth, row.Node, row.LegID)]; ok {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func (r *Backend) existingQueueAttemptsFiltered(ctx context.Context, rows []chQueueAttemptRow) ([]chQueueAttemptRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	months, monthArgs := chUniqueMonths(func() []uint32 {
		out := make([]uint32, len(rows))
		for i, row := range rows {
			out[i] = row.CallMonth
		}
		return out
	}())
	args := append([]any{}, monthArgs...)
	for _, row := range rows {
		args = append(args, row.CallMonth, row.ID)
	}
	query := "SELECT call_month, id FROM cdr_queue_attempts WHERE call_month IN (" +
		chInPlaceholders(len(months)) + ") AND (call_month, id) IN (" +
		chTuplePlaceholders(len(rows), 2) + ")"
	var existing []struct {
		CallMonth uint32 `gorm:"column:call_month"`
		ID        string `gorm:"column:id"`
	}
	if err := r.ch.WithContext(ctx).Raw(query, args...).Scan(&existing).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		seen[chQueueAttemptKey(row.CallMonth, row.ID)] = struct{}{}
	}
	out := rows[:0]
	for _, row := range rows {
		if _, ok := seen[chQueueAttemptKey(row.CallMonth, row.ID)]; ok {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func (r *Backend) existingFlowsFiltered(ctx context.Context, rows []chFlowStepRow) ([]chFlowStepRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	months, monthArgs := chUniqueMonths(func() []uint32 {
		out := make([]uint32, len(rows))
		for i, row := range rows {
			out[i] = row.CallMonth
		}
		return out
	}())
	args := append([]any{}, monthArgs...)
	for _, row := range rows {
		args = append(args, row.CallMonth, row.ID)
	}
	query := "SELECT call_month, id FROM flow_run_steps WHERE call_month IN (" +
		chInPlaceholders(len(months)) + ") AND (call_month, id) IN (" +
		chTuplePlaceholders(len(rows), 2) + ")"
	var existing []struct {
		CallMonth uint32 `gorm:"column:call_month"`
		ID        string `gorm:"column:id"`
	}
	if err := r.ch.WithContext(ctx).Raw(query, args...).Scan(&existing).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(existing))
	for _, row := range existing {
		seen[chFlowStepKey(row.CallMonth, row.ID)] = struct{}{}
	}
	out := rows[:0]
	for _, row := range rows {
		if _, ok := seen[chFlowStepKey(row.CallMonth, row.ID)]; ok {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func chCallKey(month uint32, node, callID string) string {
	return fmtKey(month, node, callID)
}

func chLegKey(month uint32, node, legID string) string {
	return fmtKey(month, node, legID)
}

func chQueueAttemptKey(month uint32, id string) string {
	return fmtKey(month, id)
}

func chFlowStepKey(month uint32, id string) string {
	return fmtKey(month, id)
}

func fmtKey(month uint32, parts ...string) string {
	var b strings.Builder
	b.WriteString(strconv.FormatUint(uint64(month), 10))
	for _, part := range parts {
		b.WriteByte(0)
		b.WriteString(part)
	}
	return b.String()
}
