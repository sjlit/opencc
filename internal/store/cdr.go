package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sjlit/opencc/internal/cdr"
)

type CDRRepository struct {
	db *sql.DB
}

func (s *Store) CDR() *CDRRepository {
	return &CDRRepository{db: s.db}
}

// UpsertCall writes one call and its current leg snapshots in a single
// transaction. The unique keys make retries idempotent.
func (r *CDRRepository) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO cdr_flows (
	domain, fs_node, call_uuid, node_id, name, type, arguments, result, error, start_epoch, end_epoch
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.Domain, record.FSNode, record.CallUUID, record.NodeID, record.Name, record.Type,
		record.Arguments, record.Result, record.Error, record.StartEpoch, record.EndEpoch,
	)
	if err != nil {
		return fmt.Errorf("insert cdr flow %s/%s: %w", record.CallUUID, record.NodeID, err)
	}
	return nil
}

func (r *CDRRepository) UpsertCall(ctx context.Context, call cdr.CallRecord, legs []cdr.LegRecord) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cdr transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	interrupted := 0
	if call.Status == "interrupted" {
		interrupted = 1
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO cdr_calls (
	node, call_uuid, domain, direction, caller, callee, status,
	start_epoch, answer_epoch, hangup_epoch, bill_seconds, hangup_cause, interrupted
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
	domain = VALUES(domain),
	direction = VALUES(direction),
	caller = VALUES(caller),
	callee = VALUES(callee),
	status = VALUES(status),
	start_epoch = VALUES(start_epoch),
	answer_epoch = VALUES(answer_epoch),
	hangup_epoch = VALUES(hangup_epoch),
	bill_seconds = VALUES(bill_seconds),
	hangup_cause = VALUES(hangup_cause),
	interrupted = VALUES(interrupted)`,
		call.Node, call.CallUUID, call.Domain, call.Direction, call.Caller, call.Callee,
		call.Status, call.StartEpoch, call.AnswerEpoch, call.HangupEpoch,
		call.BillSeconds, call.HangupCause, interrupted,
	)
	if err != nil {
		return fmt.Errorf("upsert cdr call %s: %w", call.CallUUID, err)
	}

	for _, leg := range legs {
		_, err = tx.ExecContext(ctx, `
INSERT INTO cdr_legs (
	node, call_uuid, leg_uuid, domain, direction, status,
	start_epoch, answer_epoch, hangup_epoch, hangup_cause
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
	call_uuid = VALUES(call_uuid),
	domain = VALUES(domain),
	direction = VALUES(direction),
	status = VALUES(status),
	start_epoch = VALUES(start_epoch),
	answer_epoch = VALUES(answer_epoch),
	hangup_epoch = VALUES(hangup_epoch),
	hangup_cause = VALUES(hangup_cause)`,
			leg.Node, leg.CallUUID, leg.LegUUID, leg.Domain, leg.Direction, leg.Status,
			leg.StartEpoch, leg.AnswerEpoch, leg.HangupEpoch, leg.HangupCause,
		)
		if err != nil {
			return fmt.Errorf("upsert cdr leg %s: %w", leg.LegUUID, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit cdr transaction: %w", err)
	}
	return nil
}
