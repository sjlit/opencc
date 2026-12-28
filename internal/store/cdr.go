package store

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"sort"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

type CDRRepository struct {
	db    *gorm.DB
	locks *cdrCallLocks
}

func (s *Store) CDR() *CDRRepository {
	if s.cdrLocks == nil {
		s.cdrLocks = newCDRCallLocks()
	}
	return &CDRRepository{db: s.db, locks: s.cdrLocks}
}

const cdrLockShardCount = 64

// cdrCallLocks serializes CDR call and queue-attempt writes for the same
// node/call pair. The two asynchronous CDR writers must not update the same
// cdr_calls row through overlapping snapshots (MariaDB 12 returns ER_CHECKREAD
// 1020 in that case).
type cdrCallLocks struct {
	shards [cdrLockShardCount]sync.Mutex
}

func newCDRCallLocks() *cdrCallLocks { return &cdrCallLocks{} }

func (l *cdrCallLocks) lock(keys []string) func() {
	if l == nil || len(keys) == 0 {
		return func() {}
	}
	shardSet := make(map[int]struct{}, len(keys))
	for _, key := range keys {
		h := fnv.New32a()
		_, _ = h.Write([]byte(key))
		shardSet[int(h.Sum32()%cdrLockShardCount)] = struct{}{}
	}
	shards := make([]int, 0, len(shardSet))
	for shard := range shardSet {
		shards = append(shards, shard)
	}
	sort.Ints(shards)
	for _, shard := range shards {
		l.shards[shard].Lock()
	}
	return func() {
		for i := len(shards) - 1; i >= 0; i-- {
			l.shards[shards[i]].Unlock()
		}
	}
}

func (r *CDRRepository) transaction(ctx context.Context, fn func(*gorm.DB) error) error {
	tx := r.db.WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if tx.Error != nil {
		return tx.Error
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback().Error
		return err
	}
	return tx.Commit().Error
}

const cdrChunkSize = 500

func (r *CDRRepository) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	if record.ExecID == "" {
		return fmt.Errorf("insert flow run step: missing exec_id")
	}
	row := flowRunStepRow(record)
	err := r.db.WithContext(ctx).Clauses(flowRunStepUpsertClause()).Create(&row).Error
	if err != nil {
		return fmt.Errorf("insert flow run step %s/%s: %w", record.CallID, record.FlowNodeID, err)
	}
	return nil
}

// InsertFlows persists a batch of flow steps in one upsert. Rows are
// deduplicated by id because some databases reject updating the same conflict
// key twice in one statement.
func (r *CDRRepository) InsertFlows(ctx context.Context, records []cdr.FlowRecord) error {
	if len(records) == 0 {
		return nil
	}
	rows := make([]model.FlowRunStep, 0, len(records))
	index := make(map[string]int, len(records))
	for _, record := range records {
		if record.ExecID == "" {
			return fmt.Errorf("insert flow run step: missing exec_id")
		}
		row := flowRunStepRow(record)
		if pos, ok := index[row.ID]; ok {
			rows[pos] = row
			continue
		}
		index[row.ID] = len(rows)
		rows = append(rows, row)
	}
	if err := r.db.WithContext(ctx).Clauses(flowRunStepUpsertClause()).
		CreateInBatches(rows, cdrChunkSize).Error; err != nil {
		return fmt.Errorf("insert %d flow run steps: %w", len(rows), err)
	}
	return nil
}

func flowRunStepRow(record cdr.FlowRecord) model.FlowRunStep {
	return model.FlowRunStep{
		ID:          record.ExecID,
		RunID:       record.RunID,
		Domain:      record.Domain,
		Node:        record.Node,
		CallID:      record.CallID,
		Seq:         record.Seq,
		FlowID:      record.FlowID,
		FlowVersion: record.FlowVersion,
		NodeID:      record.FlowNodeID,
		Title:       record.Title,
		Runnable:    record.Runnable,
		Arguments:   record.Arguments,
		Result:      record.Result,
		Error:       record.Error,
		StartedAt:   timebase.In(record.StartedAt),
		EndedAt:     timebase.In(record.EndedAt),
	}
}

func flowRunStepUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"run_id", "domain", "node", "call_id", "seq", "flow_id", "flow_version",
			"node_id", "title", "runnable", "arguments", "result", "error",
			"started_at", "ended_at",
		}),
	}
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
	keys := make([]string, 0, len(calls))
	for _, call := range calls {
		keys = append(keys, call.Node+"\x00"+call.CallID)
	}
	unlock := r.locks.lock(keys)
	defer unlock()
	return r.transaction(ctx, func(tx *gorm.DB) error {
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
		return markCDRRecordsDirtyTx(tx, records)
	})
}

// UpdateLegRecording attaches a recording ID to one leg. It is a targeted
// update so a late recording start cannot overwrite the final leg snapshot.
// It takes the same per-call lock as UpsertCalls so the leg row is never
// updated by two writers at once.
func (r *CDRRepository) UpdateLegRecording(
	ctx context.Context,
	node, legID, recordingID string,
) error {
	var callID string
	if err := r.db.WithContext(ctx).
		Model(&model.CDRLeg{}).
		Where("node = ? AND leg_id = ?", node, legID).
		Limit(1).
		Pluck("call_id", &callID).Error; err != nil {
		return fmt.Errorf("load cdr leg call %s: %w", legID, err)
	}
	if callID != "" {
		unlock := r.locks.lock([]string{node + "\x00" + callID})
		defer unlock()
	}
	result := r.db.WithContext(ctx).
		Model(&model.CDRLeg{}).
		Where("node = ? AND leg_id = ?", node, legID).
		Update("recording_id", nullableString(recordingID))
	if result.Error != nil {
		return fmt.Errorf("update cdr leg recording %s: %w", legID, result.Error)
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
	return r.transaction(ctx, func(tx *gorm.DB) error {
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
		return markQueueAttemptsDirtyTx(tx, rows)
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
		if !row.Finished {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return rows, nil
	}
	var finalIDs []string
	if err := tx.Model(&model.CDRQueueAttempt{}).
		Where("id IN ? AND finished = ?", ids, true).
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
		if _, ok := final[row.ID]; ok && !row.Finished {
			continue
		}
		filtered = append(filtered, row)
	}
	return filtered, nil
}

func queueAttemptUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "node", "call_id", "queue_name", "enqueued_at",
			"dequeued_at", "wait_seconds", "max_wait_seconds",
			"service_level_target_seconds", "result", "answered_leg_id",
			"answered_device_number", "answered_user_id", "finished",
			"finalized_at", "updated_at",
		}),
	}
}

func callUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "call_id"}},
		// queue_wait_seconds and last_queue_name are owned by
		// UpsertQueueAttempts: they are summaries derived from
		// cdr_queue_attempts and are not present in the Call snapshot.
		// Updating them from every call snapshot would reset the values after
		// the queue attempt writer had already stored them.
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "direction", "caller", "callee", "caller_device_number",
			"last_agent_user_id", "last_agent_username", "last_agent_device_number",
			"state", "end_reason", "started_at", "answered_at",
			"first_agent_answered_at", "hangup_at", "finalized_at", "bill_seconds",
			"agent_talk_seconds", "transfer_count",
			"hangup_cause", "updated_at",
		}),
	}
}

func legUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "leg_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"call_id", "domain", "device_number", "user_id", "leg_role",
			"trunk_name", "gateway_name", "direction", "state",
			"queue_attempt_id", "queue_name", "primary",
			"started_at", "answered_at", "bridged_at", "hangup_at",
			"bill_seconds", "hangup_cause", "updated_at",
		}),
	}
}

func dedupeCalls(records []cdr.Record) []model.CDRCall {
	index := make(map[string]int, len(records))
	result := make([]model.CDRCall, 0, len(records))
	for _, record := range records {
		call := record.Call
		key := call.Node + "\x00" + call.CallID
		row := model.CDRCall{
			Node:                  call.Node,
			CallID:                call.CallID,
			Domain:                call.Domain,
			Direction:             call.Direction,
			Caller:                call.Caller,
			Callee:                call.Callee,
			CallerDeviceNumber:    call.CallerDeviceNumber,
			LastAgentUserID:       call.LastAgentUserID,
			LastAgentUsername:     call.LastAgentUsername,
			LastAgentDeviceNumber: call.LastAgentDeviceNumber,
			State:                 call.State,
			EndReason:             call.EndReason,
			StartedAt:             timebase.In(call.StartedAt),
			AnsweredAt:            timePtr(call.AnsweredAt),
			FirstAgentAnsweredAt:  timePtr(call.FirstAgentAnsweredAt),
			HangupAt:              timePtr(call.HangupAt),
			BillSeconds:           call.BillSeconds,
			AgentTalkSeconds:      call.AgentTalkSeconds,
			TransferCount:         call.TransferCount,
			HangupCause:           call.HangupCause,
		}
		if record.Final || call.State == "ended" {
			now := timebase.Now()
			row.FinalizedAt = &now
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
			ID:                        record.ID,
			Domain:                    record.Domain,
			Node:                      record.Node,
			CallID:                    record.CallID,
			QueueName:                 record.QueueName,
			EnqueuedAt:                timebase.In(record.EnqueuedAt),
			DequeuedAt:                timePtr(record.DequeuedAt),
			WaitSeconds:               record.WaitSeconds,
			MaxWaitSeconds:            record.MaxWaitSeconds,
			ServiceLevelTargetSeconds: record.ServiceLevelTargetSeconds,
			Result:                    record.Result,
			AnsweredLegID:             nullableString(record.AnsweredLegID),
			AnsweredDeviceNumber:      record.AnsweredDeviceNumber,
			AnsweredUserID:            record.AnsweredUserID,
			Finished:                  record.Finished,
		}
		if record.Finished {
			now := timebase.Now()
			row.FinalizedAt = &now
		}
		if pos, ok := index[record.ID]; ok {
			existing := result[pos]
			if existing.Finished && !row.Finished {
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
			key := leg.Node + "\x00" + leg.LegID
			row := model.CDRLeg{
				Node:           leg.Node,
				CallID:         leg.CallID,
				LegID:          leg.LegID,
				Domain:         leg.Domain,
				DeviceNumber:   leg.DeviceNumber,
				UserID:         leg.UserID,
				LegRole:        leg.LegRole,
				TrunkName:      leg.TrunkName,
				GatewayName:    leg.GatewayName,
				Direction:      leg.Direction,
				State:          leg.State,
				QueueAttemptID: nullableString(leg.QueueAttemptID),
				QueueName:      leg.QueueName,
				RecordingID:    nullableString(leg.RecordingID),
				Primary:        leg.Primary,
				StartedAt:      timebase.In(leg.StartedAt),
				AnsweredAt:     timePtr(leg.AnsweredAt),
				BridgedAt:      timePtr(leg.BridgedAt),
				HangupAt:       timePtr(leg.HangupAt),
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
