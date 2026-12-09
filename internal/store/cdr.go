package store

import (
	"context"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
)

type CDRRepository struct {
	db *gorm.DB
}

func (s *Store) CDR() *CDRRepository {
	return &CDRRepository{db: s.db}
}

const cdrChunkSize = 500

func (r *CDRRepository) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	row := model.CDRFlow{
		Domain:     record.Domain,
		FSNode:     record.FSNode,
		CallUUID:   record.CallUUID,
		ExecID:     nullableString(record.ExecID),
		NodeID:     record.NodeID,
		Name:       record.Name,
		Type:       record.Type,
		Arguments:  record.Arguments,
		Result:     record.Result,
		Error:      record.Error,
		StartEpoch: record.StartEpoch,
		EndEpoch:   record.EndEpoch,
	}
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "fs_node"}, {Name: "exec_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"node_id", "name", "type", "arguments", "result", "error",
			"start_epoch", "end_epoch",
		}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("insert cdr flow %s/%s: %w", record.CallUUID, record.NodeID, err)
	}
	return nil
}

// UpsertCall writes one call and its current leg snapshots. It is a thin
// wrapper around UpsertCalls so single and batch writes share the same code.
func (r *CDRRepository) UpsertCall(ctx context.Context, call cdr.CallRecord, legs []cdr.LegRecord) error {
	return r.UpsertCalls(ctx, []cdr.Record{{Call: call, Legs: legs}})
}

// UpsertCalls writes a batch of calls and legs in one transaction. Rows are
// deduplicated by their conflict keys first: PostgreSQL rejects an
// ON CONFLICT DO UPDATE statement that touches the same row twice.
func (r *CDRRepository) UpsertCalls(ctx context.Context, records []cdr.Record) error {
	if len(records) == 0 {
		return nil
	}
	calls := dedupeCalls(records)
	legs := dedupeLegs(records)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(calls) > 0 {
			if err := tx.Clauses(callUpsertClause()).CreateInBatches(calls, cdrChunkSize).Error; err != nil {
				return fmt.Errorf("upsert cdr calls: %w", err)
			}
		}
		if len(legs) > 0 {
			if err := tx.Clauses(legUpsertClause()).CreateInBatches(legs, cdrChunkSize).Error; err != nil {
				return fmt.Errorf("upsert cdr legs: %w", err)
			}
		}
		return nil
	})
}

func callUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "call_uuid"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "direction", "caller", "callee", "device", "status",
			"start_epoch", "answer_epoch", "hangup_epoch", "bill_seconds",
			"hangup_cause", "interrupted", "updated_at",
		}),
	}
}

func legUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "leg_uuid"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"call_uuid", "domain", "device", "direction", "status",
			"start_epoch", "answer_epoch", "hangup_epoch", "hangup_cause", "updated_at",
		}),
	}
}

func dedupeCalls(records []cdr.Record) []model.CDRCall {
	index := make(map[string]int, len(records))
	result := make([]model.CDRCall, 0, len(records))
	for _, record := range records {
		call := record.Call
		key := call.Node + "\x00" + call.CallUUID
		row := model.CDRCall{
			Node:        call.Node,
			CallUUID:    call.CallUUID,
			Domain:      call.Domain,
			Direction:   call.Direction,
			Caller:      call.Caller,
			Callee:      call.Callee,
			Device:      call.Device,
			Status:      call.Status,
			StartEpoch:  call.StartEpoch,
			AnswerEpoch: call.AnswerEpoch,
			HangupEpoch: call.HangupEpoch,
			BillSeconds: call.BillSeconds,
			HangupCause: call.HangupCause,
			Interrupted: call.Status == "interrupted",
		}
		if pos, ok := index[key]; ok {
			result[pos] = row
			continue
		}
		index[key] = len(result)
		result = append(result, row)
	}
	return result
}

func dedupeLegs(records []cdr.Record) []model.CDRLeg {
	index := make(map[string]int)
	result := make([]model.CDRLeg, 0)
	for _, record := range records {
		for _, leg := range record.Legs {
			key := leg.Node + "\x00" + leg.LegUUID
			row := model.CDRLeg{
				Node:        leg.Node,
				CallUUID:    leg.CallUUID,
				LegUUID:     leg.LegUUID,
				Domain:      leg.Domain,
				Device:      leg.Device,
				Direction:   leg.Direction,
				Status:      leg.Status,
				StartEpoch:  leg.StartEpoch,
				AnswerEpoch: leg.AnswerEpoch,
				HangupEpoch: leg.HangupEpoch,
				HangupCause: leg.HangupCause,
			}
			if pos, ok := index[key]; ok {
				result[pos] = row
				continue
			}
			index[key] = len(result)
			result = append(result, row)
		}
	}
	return result
}
