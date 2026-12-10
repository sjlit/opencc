package store

import (
	"context"
	"fmt"
	"strings"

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

// UpdateLegRecording attaches a recording ID to one leg. It is a targeted
// update so a late recording start cannot overwrite the final leg snapshot.
func (r *CDRRepository) UpdateLegRecording(
	ctx context.Context,
	node, legUUID, recordingID string,
) error {
	result := r.db.WithContext(ctx).
		Model(&model.CDRLeg{}).
		Where("node = ? AND leg_uuid = ?", node, legUUID).
		Update("recording_id", nullableString(recordingID))
	if result.Error != nil {
		return fmt.Errorf("update cdr leg recording %s: %w", legUUID, result.Error)
	}
	return nil
}

// UpsertQueueAttempt writes one queue attempt. It is idempotent by attempt ID.
func (r *CDRRepository) UpsertQueueAttempt(ctx context.Context, record cdr.QueueAttemptRecord) error {
	return r.UpsertQueueAttempts(ctx, []cdr.QueueAttemptRecord{record})
}

// UpsertQueueAttempts writes a batch of queue attempts in one transaction.
func (r *CDRRepository) UpsertQueueAttempts(ctx context.Context, records []cdr.QueueAttemptRecord) error {
	if len(records) == 0 {
		return nil
	}
	rows := dedupeQueueAttempts(records)
	calls := make(map[string]cdr.QueueAttemptRecord, len(rows))
	for _, record := range records {
		calls[record.Node+"\x00"+record.CallUUID] = record
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rows, err := dropFinalQueueAttemptOverwrites(tx, rows)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			if err := tx.Clauses(queueAttemptUpsertClause()).
				CreateInBatches(rows, cdrChunkSize).Error; err != nil {
				return fmt.Errorf("upsert cdr queue attempts: %w", err)
			}
		}
		for _, record := range calls {
			if err := updateCallQueueWait(tx, record.Node, record.CallUUID); err != nil {
				return err
			}
		}
		return nil
	})
}

// dropFinalQueueAttemptOverwrites prevents a delayed in-progress update from
// regressing a row that already reached a terminal result.
func dropFinalQueueAttemptOverwrites(
	tx *gorm.DB,
	rows []model.CDRQueueAttempt,
) ([]model.CDRQueueAttempt, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if !row.Final {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return rows, nil
	}
	var finalIDs []string
	if err := tx.Model(&model.CDRQueueAttempt{}).
		Where("id IN ? AND final = ?", ids, true).
		Pluck("id", &finalIDs).Error; err != nil {
		return nil, fmt.Errorf("check final cdr queue attempts: %w", err)
	}
	if len(finalIDs) == 0 {
		return rows, nil
	}
	final := make(map[string]struct{}, len(finalIDs))
	for _, id := range finalIDs {
		final[id] = struct{}{}
	}
	filtered := make([]model.CDRQueueAttempt, 0, len(rows))
	for _, row := range rows {
		if _, ok := final[row.ID]; ok && !row.Final {
			continue
		}
		filtered = append(filtered, row)
	}
	return filtered, nil
}

// updateCallQueueWait keeps the call summary column consistent with the
// authoritative queue attempt rows. It is idempotent and can run after every
// attempt update.
func updateCallQueueWait(tx *gorm.DB, node, callUUID string) error {
	base := tx.Model(&model.CDRQueueAttempt{}).
		Where("node = ? AND call_uuid = ? AND final = ?", node, callUUID, true)
	var total int64
	if err := base.Session(&gorm.Session{}).
		Select("COALESCE(SUM(wait_seconds), 0)").
		Scan(&total).Error; err != nil {
		return fmt.Errorf("sum cdr queue wait %s: %w", callUUID, err)
	}
	updates := map[string]any{"queue_wait_seconds": total}
	var lastQueue string
	if err := base.Session(&gorm.Session{}).
		Order("enqueue_epoch DESC, id DESC").
		Limit(1).
		Pluck("queue", &lastQueue).Error; err != nil {
		return fmt.Errorf("last cdr queue %s: %w", callUUID, err)
	}
	if strings.TrimSpace(lastQueue) != "" {
		updates["last_queue"] = lastQueue
	}
	if err := tx.Model(&model.CDRCall{}).
		Where("node = ? AND call_uuid = ?", node, callUUID).
		Updates(updates).Error; err != nil {
		return fmt.Errorf("update cdr call queue summary %s: %w", callUUID, err)
	}
	return nil
}

func queueAttemptUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "node", "call_uuid", "queue", "enqueue_epoch",
			"dequeue_epoch", "wait_seconds", "max_wait_seconds",
			"service_level_seconds", "result", "answered_leg_uuid", "final",
			"updated_at",
		}),
	}
}

func callUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "call_uuid"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "direction", "caller", "callee", "device", "last_agent",
			"status", "end_reason", "start_epoch", "answer_epoch",
			"first_agent_answer_epoch", "hangup_epoch", "bill_seconds",
			"agent_talk_seconds", "transfer_count",
			"hangup_cause", "interrupted", "updated_at",
		}),
	}
}

func legUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "leg_uuid"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"call_uuid", "domain", "device", "role", "trunk", "gateway",
			"direction", "status", "queue_attempt_id", "queue", "primary", "start_epoch",
			"answer_epoch", "bridged_epoch", "hangup_epoch", "bill_seconds",
			"hangup_cause", "updated_at",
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
			Node:                  call.Node,
			CallUUID:              call.CallUUID,
			Domain:                call.Domain,
			Direction:             call.Direction,
			Caller:                call.Caller,
			Callee:                call.Callee,
			Device:                call.Device,
			LastAgent:             call.LastAgent,
			LastQueue:             call.LastQueue,
			Status:                call.Status,
			EndReason:             call.EndReason,
			StartEpoch:            call.StartEpoch,
			AnswerEpoch:           call.AnswerEpoch,
			FirstAgentAnswerEpoch: call.FirstAgentAnswerEpoch,
			HangupEpoch:           call.HangupEpoch,
			BillSeconds:           call.BillSeconds,
			AgentTalkSeconds:      call.AgentTalkSeconds,
			QueueWaitSeconds:      call.QueueWaitSeconds,
			TransferCount:         call.TransferCount,
			HangupCause:           call.HangupCause,
			Interrupted:           call.Status == "interrupted",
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

func dedupeQueueAttempts(records []cdr.QueueAttemptRecord) []model.CDRQueueAttempt {
	index := make(map[string]int, len(records))
	result := make([]model.CDRQueueAttempt, 0, len(records))
	for _, record := range records {
		row := model.CDRQueueAttempt{
			ID:                  record.ID,
			Domain:              record.Domain,
			Node:                record.Node,
			CallUUID:            record.CallUUID,
			Queue:               record.Queue,
			EnqueueEpoch:        record.EnqueueEpoch,
			DequeueEpoch:        record.DequeueEpoch,
			WaitSeconds:         record.WaitSeconds,
			MaxWaitSeconds:      record.MaxWaitSeconds,
			ServiceLevelSeconds: record.ServiceLevelSeconds,
			Result:              record.Result,
			AnsweredLegUUID:     nullableString(record.AnsweredLegUUID),
			Final:               record.Final,
		}
		if pos, ok := index[record.ID]; ok {
			existing := result[pos]
			if existing.Final && !row.Final {
				continue
			}
			result[pos] = row
			continue
		}
		index[record.ID] = len(result)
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
				Node:           leg.Node,
				CallUUID:       leg.CallUUID,
				LegUUID:        leg.LegUUID,
				Domain:         leg.Domain,
				Device:         leg.Device,
				Role:           leg.Role,
				Trunk:          leg.Trunk,
				Gateway:        leg.Gateway,
				Direction:      leg.Direction,
				Status:         leg.Status,
				QueueAttemptID: nullableString(leg.QueueAttemptID),
				Queue:          leg.Queue,
				RecordingID:    nullableString(leg.RecordingID),
				Primary:        leg.Primary,
				StartEpoch:     leg.StartEpoch,
				AnswerEpoch:    leg.AnswerEpoch,
				BridgedEpoch:   leg.BridgedEpoch,
				HangupEpoch:    leg.HangupEpoch,
				BillSeconds:    leg.BillSeconds,
				HangupCause:    leg.HangupCause,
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
