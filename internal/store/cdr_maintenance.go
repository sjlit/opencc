package store

import (
	"context"
	"fmt"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

// activeCDRStatuses are the call lifecycle states written by cdr.Sink for a
// call that has not finished. "in_progress" is kept for legacy/manual rows.
const activeCDRStatuses = `'initiated','ringing','answered','bridged','ending','in_progress'`

// ListStaleCalls returns unfinished calls started before the given epoch.
func (r *CDRRepository) ListStaleCalls(ctx context.Context, before int64, limit int) ([]cdr.StaleCall, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT node, call_uuid, start_epoch
FROM cdr_calls
WHERE status IN (`+activeCDRStatuses+`) AND start_epoch > 0 AND start_epoch < ?
ORDER BY start_epoch
LIMIT ?`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list stale cdr calls: %w", err)
	}
	defer rows.Close()

	result := make([]cdr.StaleCall, 0)
	for rows.Next() {
		var call cdr.StaleCall
		if err = rows.Scan(&call.Node, &call.CallUUID, &call.StartEpoch); err != nil {
			return nil, fmt.Errorf("scan stale cdr call: %w", err)
		}
		result = append(result, call)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list stale cdr calls: %w", err)
	}
	return result, nil
}

// MarkCallInterrupted closes one stale call and its still-open legs. It
// reports false when the call was already finalized by a concurrent writer.
func (r *CDRRepository) MarkCallInterrupted(ctx context.Context, node, callUUID string, at int64, cause string) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin stale cdr transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `
UPDATE cdr_calls
SET status = 'interrupted', hangup_epoch = ?, hangup_cause = ?, interrupted = 1
WHERE node = ? AND call_uuid = ? AND status IN (`+activeCDRStatuses+`)`,
		at, cause, node, callUUID)
	if err != nil {
		return false, fmt.Errorf("mark stale cdr call %s: %w", callUUID, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("mark stale cdr call %s: %w", callUUID, err)
	}
	if rows == 0 {
		return false, nil
	}
	_, err = tx.ExecContext(ctx, `
UPDATE cdr_legs
SET status = 'ended', hangup_epoch = ?, hangup_cause = ?, updated_at = ?
WHERE node = ? AND call_uuid = ? AND hangup_epoch = 0`,
		at, cause, time.Unix(at, 0), node, callUUID)
	if err != nil {
		return false, fmt.Errorf("mark stale cdr legs %s: %w", callUUID, err)
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("commit stale cdr call %s: %w", callUUID, err)
	}
	return true, nil
}
