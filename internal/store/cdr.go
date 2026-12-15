package store

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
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
	row := model.CDRFlow{
		Domain:       record.Domain,
		Node:         record.Node,
		CallID:       record.CallID,
		RunID:        record.RunID,
		ExecID:       nullableString(record.ExecID),
		FlowID:       record.FlowID,
		FlowVersion:  record.FlowVersion,
		FlowNodeID:   record.FlowNodeID,
		Title:        record.Title,
		Runnable:     record.Runnable,
		Arguments:    record.Arguments,
		Result:       record.Result,
		Error:        record.Error,
		StartedEpoch: record.StartedEpoch,
		EndedEpoch:   record.EndedEpoch,
	}
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "exec_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"run_id", "flow_id", "flow_version", "flow_node_id", "title", "runnable", "arguments", "result", "error",
			"started_epoch", "ended_epoch",
		}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("insert cdr flow %s/%s: %w", record.CallID, record.FlowNodeID, err)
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
		return nil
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
	calls := make(map[string]cdr.QueueAttemptRecord, len(rows))
	keys := make([]string, 0, len(records))
	for _, record := range records {
		calls[record.Node+"\x00"+record.CallID] = record
		keys = append(keys, record.Node+"\x00"+record.CallID)
	}
	unlock := r.locks.lock(keys)
	defer unlock()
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
		for _, record := range calls {
			if err := updateCallQueueWait(tx, record.Node, record.CallID); err != nil {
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

// updateCallQueueWait keeps the call summary column consistent with the
// authoritative queue attempt rows. It is idempotent and can run after every
// attempt update.
func updateCallQueueWait(tx *gorm.DB, node, callID string) error {
	base := tx.Model(&model.CDRQueueAttempt{}).
		Where("node = ? AND call_id = ? AND finished = ?", node, callID, true)
	var total int64
	if err := base.Session(&gorm.Session{}).
		Select("COALESCE(SUM(wait_seconds), 0)").
		Scan(&total).Error; err != nil {
		return fmt.Errorf("sum cdr queue wait %s: %w", callID, err)
	}
	updates := map[string]any{"queue_wait_seconds": total}
	var lastQueue string
	if err := base.Session(&gorm.Session{}).
		Order("enqueued_epoch DESC, id DESC").
		Limit(1).
		Pluck("queue_name", &lastQueue).Error; err != nil {
		return fmt.Errorf("last cdr queue %s: %w", callID, err)
	}
	if strings.TrimSpace(lastQueue) != "" {
		updates["last_queue_name"] = lastQueue
	}
	if err := tx.Model(&model.CDRCall{}).
		Where("node = ? AND call_id = ?", node, callID).
		Updates(updates).Error; err != nil {
		return fmt.Errorf("update cdr call queue summary %s: %w", callID, err)
	}
	return nil
}

func queueAttemptUpsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "node", "call_id", "queue_name", "enqueued_epoch",
			"dequeued_epoch", "wait_seconds", "max_wait_seconds",
			"service_level_target_seconds", "result", "answered_leg_id",
			"answered_device_number", "answered_user_id", "finished",
			"updated_at",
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
			"state", "end_reason", "started_epoch", "answered_epoch",
			"first_agent_answered_epoch", "hangup_epoch", "bill_seconds",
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
			"started_epoch", "answered_epoch", "bridged_epoch", "hangup_epoch",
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
			Node:                    call.Node,
			CallID:                  call.CallID,
			Domain:                  call.Domain,
			Direction:               call.Direction,
			Caller:                  call.Caller,
			Callee:                  call.Callee,
			CallerDeviceNumber:      call.CallerDeviceNumber,
			LastAgentUserID:         call.LastAgentUserID,
			LastAgentUsername:       call.LastAgentUsername,
			LastAgentDeviceNumber:   call.LastAgentDeviceNumber,
			LastQueueName:           call.LastQueueName,
			State:                   call.State,
			EndReason:               call.EndReason,
			StartedEpoch:            call.StartedEpoch,
			AnsweredEpoch:           call.AnsweredEpoch,
			FirstAgentAnsweredEpoch: call.FirstAgentAnsweredEpoch,
			HangupEpoch:             call.HangupEpoch,
			BillSeconds:             call.BillSeconds,
			AgentTalkSeconds:        call.AgentTalkSeconds,
			QueueWaitSeconds:        call.QueueWaitSeconds,
			TransferCount:           call.TransferCount,
			HangupCause:             call.HangupCause,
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
			EnqueuedEpoch:             record.EnqueuedEpoch,
			DequeuedEpoch:             record.DequeuedEpoch,
			WaitSeconds:               record.WaitSeconds,
			MaxWaitSeconds:            record.MaxWaitSeconds,
			ServiceLevelTargetSeconds: record.ServiceLevelTargetSeconds,
			Result:                    record.Result,
			AnsweredLegID:             nullableString(record.AnsweredLegID),
			AnsweredDeviceNumber:      record.AnsweredDeviceNumber,
			AnsweredUserID:            record.AnsweredUserID,
			Finished:                  record.Finished,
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
				StartedEpoch:   leg.StartedEpoch,
				AnsweredEpoch:  leg.AnsweredEpoch,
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
