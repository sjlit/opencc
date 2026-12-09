package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/sjlit/opencc/internal/cdr"
)

type CDRRepository struct {
	db *sql.DB
}

func (s *Store) CDR() *CDRRepository {
	return &CDRRepository{db: s.db}
}

const upsertCDRCallSQL = `
INSERT INTO cdr_calls (
	node, call_uuid, domain, direction, caller, callee, device, status,
	start_epoch, answer_epoch, hangup_epoch, bill_seconds, hangup_cause, interrupted
) VALUES `

const upsertCDRCallUpdate = `
ON DUPLICATE KEY UPDATE
	domain = VALUES(domain),
	direction = VALUES(direction),
	caller = VALUES(caller),
	callee = VALUES(callee),
	device = VALUES(device),
	status = VALUES(status),
	start_epoch = VALUES(start_epoch),
	answer_epoch = VALUES(answer_epoch),
	hangup_epoch = VALUES(hangup_epoch),
	bill_seconds = VALUES(bill_seconds),
	hangup_cause = VALUES(hangup_cause),
	interrupted = VALUES(interrupted)`

const upsertCDRLegSQL = `
INSERT INTO cdr_legs (
	node, call_uuid, leg_uuid, domain, device, direction, status,
	start_epoch, answer_epoch, hangup_epoch, hangup_cause
) VALUES `

const upsertCDRLegUpdate = `
ON DUPLICATE KEY UPDATE
	call_uuid = VALUES(call_uuid),
	domain = VALUES(domain),
	device = VALUES(device),
	direction = VALUES(direction),
	status = VALUES(status),
	start_epoch = VALUES(start_epoch),
	answer_epoch = VALUES(answer_epoch),
	hangup_epoch = VALUES(hangup_epoch),
	hangup_cause = VALUES(hangup_cause)`

const (
	cdrCallColumns = 14
	cdrLegColumns  = 11
	cdrChunkSize   = 500
)

func (r *CDRRepository) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	var execID any
	if record.ExecID != "" {
		execID = record.ExecID
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO cdr_flows (
	domain, fs_node, call_uuid, exec_id, node_id, name, type, arguments, result, error, start_epoch, end_epoch
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
	node_id = VALUES(node_id),
	name = VALUES(name),
	type = VALUES(type),
	arguments = VALUES(arguments),
	result = VALUES(result),
	error = VALUES(error),
	start_epoch = VALUES(start_epoch),
	end_epoch = VALUES(end_epoch)`,
		record.Domain, record.FSNode, record.CallUUID, execID, record.NodeID, record.Name, record.Type,
		record.Arguments, record.Result, record.Error, record.StartEpoch, record.EndEpoch,
	)
	if err != nil {
		return fmt.Errorf("insert cdr flow %s/%s: %w", record.CallUUID, record.NodeID, err)
	}
	return nil
}

// UpsertCall writes one call and its current leg snapshots. It is a thin
// wrapper around UpsertCalls so single and batch writes share the same SQL.
func (r *CDRRepository) UpsertCall(ctx context.Context, call cdr.CallRecord, legs []cdr.LegRecord) error {
	return r.UpsertCalls(ctx, []cdr.Record{{Call: call, Legs: legs}})
}

// UpsertCalls writes a batch of calls and legs in one transaction. Calls and
// legs are sent as multi-row INSERT statements (chunked to keep packets small),
// which amortizes both commit/fsync and network round trips.
func (r *CDRRepository) UpsertCalls(ctx context.Context, records []cdr.Record) error {
	if len(records) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cdr transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for start := 0; start < len(records); start += cdrChunkSize {
		end := start + cdrChunkSize
		if end > len(records) {
			end = len(records)
		}
		if err = upsertCallChunk(ctx, tx, records[start:end]); err != nil {
			return err
		}
	}

	legs := make([]cdr.LegRecord, 0, len(records))
	for _, record := range records {
		legs = append(legs, record.Legs...)
	}
	for start := 0; start < len(legs); start += cdrChunkSize {
		end := start + cdrChunkSize
		if end > len(legs) {
			end = len(legs)
		}
		if err = upsertLegChunk(ctx, tx, legs[start:end]); err != nil {
			return err
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit cdr transaction: %w", err)
	}
	return nil
}

func upsertCallChunk(ctx context.Context, tx *sql.Tx, records []cdr.Record) error {
	query := upsertCDRCallSQL + placeholders(len(records), cdrCallColumns) + upsertCDRCallUpdate
	args := make([]any, 0, len(records)*cdrCallColumns)
	for _, record := range records {
		call := record.Call
		interrupted := 0
		if call.Status == "interrupted" {
			interrupted = 1
		}
		args = append(args,
			call.Node, call.CallUUID, call.Domain, call.Direction, call.Caller, call.Callee,
			call.Device, call.Status, call.StartEpoch, call.AnswerEpoch, call.HangupEpoch,
			call.BillSeconds, call.HangupCause, interrupted,
		)
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert cdr calls: %w", err)
	}
	return nil
}

func upsertLegChunk(ctx context.Context, tx *sql.Tx, legs []cdr.LegRecord) error {
	query := upsertCDRLegSQL + placeholders(len(legs), cdrLegColumns) + upsertCDRLegUpdate
	args := make([]any, 0, len(legs)*cdrLegColumns)
	for _, leg := range legs {
		args = append(args,
			leg.Node, leg.CallUUID, leg.LegUUID, leg.Domain, leg.Device, leg.Direction, leg.Status,
			leg.StartEpoch, leg.AnswerEpoch, leg.HangupEpoch, leg.HangupCause,
		)
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert cdr legs: %w", err)
	}
	return nil
}

func placeholders(rows, columns int) string {
	var builder strings.Builder
	builder.Grow(rows * (columns*2 + 3))
	for row := 0; row < rows; row++ {
		if row > 0 {
			builder.WriteByte(',')
		}
		builder.WriteByte('(')
		for column := 0; column < columns; column++ {
			if column > 0 {
				builder.WriteByte(',')
			}
			builder.WriteByte('?')
		}
		builder.WriteByte(')')
	}
	return builder.String()
}
