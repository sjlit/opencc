package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

const chFinalVersionBit = uint64(1) << 63

type clickhouseCDRBackend struct {
	db              *gorm.DB // MySQL/PostgreSQL control-plane database
	ch              *gorm.DB // ClickHouse CDR database
	database        string
	loc             *time.Location
	locks           *cdrCallLocks
	maxCallLookback time.Duration
}

func newClickHouseCDRBackend(
	db, ch *gorm.DB, database, timezone string, locks *cdrCallLocks,
) *clickhouseCDRBackend {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		loc = time.Local
	}
	if locks == nil {
		locks = newCDRCallLocks()
	}
	return &clickhouseCDRBackend{
		db: db, ch: ch, database: database, loc: loc, locks: locks,
		maxCallLookback: defaultMaxCallLookback,
	}
}

func chZeroTime(loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	return time.Date(1970, 1, 1, 0, 0, 0, 0, loc)
}

func chTime(t time.Time, loc *time.Location) time.Time {
	if t.IsZero() {
		return chZeroTime(loc)
	}
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc)
}

func chParseTime(t time.Time, loc *time.Location) time.Time {
	if t.IsZero() || (t.Year() == 1970 && t.Month() == time.January && t.Day() == 1) {
		return time.Time{}
	}
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc)
}

func chVersion(final bool, at time.Time) uint64 {
	micro := uint64(at.UnixMicro()) &^ chFinalVersionBit
	if final {
		micro |= chFinalVersionBit
	}
	return micro
}

func chNextVersion(previous uint64, final bool, at time.Time) uint64 {
	micro := uint64(at.UnixMicro()) &^ chFinalVersionBit
	prev := previous &^ chFinalVersionBit
	if micro <= prev {
		micro = prev + 1
	}
	if final || previous&chFinalVersionBit != 0 {
		micro |= chFinalVersionBit
	}
	return micro
}

type chCallRow struct {
	Domain                string    `gorm:"column:domain"`
	Node                  string    `gorm:"column:node"`
	CallID                string    `gorm:"column:call_id"`
	Direction             string    `gorm:"column:direction"`
	Caller                string    `gorm:"column:caller"`
	Callee                string    `gorm:"column:callee"`
	CallerDeviceNumber    string    `gorm:"column:caller_device_number"`
	LastAgentUserID       uint64    `gorm:"column:last_agent_user_id"`
	LastAgentUsername     string    `gorm:"column:last_agent_username"`
	LastAgentDeviceNumber string    `gorm:"column:last_agent_device_number"`
	State                 string    `gorm:"column:state"`
	EndReason             string    `gorm:"column:end_reason"`
	StartedAt             time.Time `gorm:"column:started_at"`
	AnsweredAt            time.Time `gorm:"column:answered_at"`
	FirstAgentAnsweredAt  time.Time `gorm:"column:first_agent_answered_at"`
	HangupAt              time.Time `gorm:"column:hangup_at"`
	FinalizedAt           time.Time `gorm:"column:finalized_at"`
	BillSeconds           int64     `gorm:"column:bill_seconds"`
	AgentTalkSeconds      int64     `gorm:"column:agent_talk_seconds"`
	TransferCount         int32     `gorm:"column:transfer_count"`
	HangupCause           string    `gorm:"column:hangup_cause"`
	CreatedAt             time.Time `gorm:"column:created_at;autoCreateTime:false;autoUpdateTime:false"`
	UpdatedAt             time.Time `gorm:"column:updated_at;autoCreateTime:false;autoUpdateTime:false"`
	Version               uint64    `gorm:"column:version"`
}

func (chCallRow) TableName() string { return "cdr_calls" }

func chCallRowFromRecord(call cdr.CallRecord, final bool, now time.Time, loc *time.Location) chCallRow {
	started := timebase.In(call.StartedAt)
	finalized := time.Time{}
	if final {
		finalized = now
	}
	created := started
	if created.IsZero() {
		created = now
	}
	return chCallRow{
		Domain:                normalizeFlowDomain(call.Domain),
		Node:                  call.Node,
		CallID:                call.CallID,
		Direction:             call.Direction,
		Caller:                call.Caller,
		Callee:                call.Callee,
		CallerDeviceNumber:    call.CallerDeviceNumber,
		LastAgentUserID:       call.LastAgentUserID,
		LastAgentUsername:     call.LastAgentUsername,
		LastAgentDeviceNumber: call.LastAgentDeviceNumber,
		State:                 call.State,
		EndReason:             call.EndReason,
		StartedAt:             chTime(started, loc),
		AnsweredAt:            chTime(call.AnsweredAt, loc),
		FirstAgentAnsweredAt:  chTime(call.FirstAgentAnsweredAt, loc),
		HangupAt:              chTime(call.HangupAt, loc),
		FinalizedAt:           chTime(finalized, loc),
		BillSeconds:           call.BillSeconds,
		AgentTalkSeconds:      call.AgentTalkSeconds,
		TransferCount:         int32(call.TransferCount),
		HangupCause:           call.HangupCause,
		CreatedAt:             chTime(created, loc),
		UpdatedAt:             chTime(now, loc),
		Version:               chVersion(final, now),
	}
}

func (row chCallRow) toCDRCall(loc *time.Location) CDRCall {
	return CDRCall{
		Node:                  row.Node,
		CallID:                row.CallID,
		Domain:                row.Domain,
		Direction:             row.Direction,
		Caller:                row.Caller,
		Callee:                row.Callee,
		CallerDeviceNumber:    row.CallerDeviceNumber,
		LastAgentUserID:       row.LastAgentUserID,
		LastAgentUsername:     row.LastAgentUsername,
		LastAgentDeviceNumber: row.LastAgentDeviceNumber,
		State:                 row.State,
		EndReason:             row.EndReason,
		StartedAt:             chParseTime(row.StartedAt, loc),
		AnsweredAt:            chParseTime(row.AnsweredAt, loc),
		FirstAgentAnsweredAt:  chParseTime(row.FirstAgentAnsweredAt, loc),
		HangupAt:              chParseTime(row.HangupAt, loc),
		BillSeconds:           row.BillSeconds,
		AgentTalkSeconds:      row.AgentTalkSeconds,
		TransferCount:         int(row.TransferCount),
		HangupCause:           row.HangupCause,
		CreatedAt:             chParseTime(row.CreatedAt, loc),
		UpdatedAt:             chParseTime(row.UpdatedAt, loc),
	}
}

type chLegRow struct {
	Domain         string    `gorm:"column:domain"`
	Node           string    `gorm:"column:node"`
	CallID         string    `gorm:"column:call_id"`
	LegID          string    `gorm:"column:leg_id"`
	DeviceNumber   string    `gorm:"column:device_number"`
	UserID         uint64    `gorm:"column:user_id"`
	LegRole        string    `gorm:"column:leg_role"`
	TrunkName      string    `gorm:"column:trunk_name"`
	GatewayName    string    `gorm:"column:gateway_name"`
	Direction      string    `gorm:"column:direction"`
	State          string    `gorm:"column:state"`
	QueueAttemptID string    `gorm:"column:queue_attempt_id"`
	QueueName      string    `gorm:"column:queue_name"`
	RecordingID    string    `gorm:"column:recording_id"`
	Primary        uint8     `gorm:"column:primary"`
	StartedAt      time.Time `gorm:"column:started_at"`
	AnsweredAt     time.Time `gorm:"column:answered_at"`
	BridgedAt      time.Time `gorm:"column:bridged_at"`
	HangupAt       time.Time `gorm:"column:hangup_at"`
	BillSeconds    int64     `gorm:"column:bill_seconds"`
	HangupCause    string    `gorm:"column:hangup_cause"`
	CreatedAt      time.Time `gorm:"column:created_at;autoCreateTime:false;autoUpdateTime:false"`
	UpdatedAt      time.Time `gorm:"column:updated_at;autoCreateTime:false;autoUpdateTime:false"`
	Version        uint64    `gorm:"column:version"`
}

func (chLegRow) TableName() string { return "cdr_legs" }

func chLegRowFromRecord(leg cdr.LegRecord, final bool, now time.Time, loc *time.Location) chLegRow {
	started := timebase.In(leg.StartedAt)
	created := started
	if created.IsZero() {
		created = now
	}
	primary := uint8(0)
	if leg.Primary {
		primary = 1
	}
	return chLegRow{
		Domain:         normalizeFlowDomain(leg.Domain),
		Node:           leg.Node,
		CallID:         leg.CallID,
		LegID:          leg.LegID,
		DeviceNumber:   leg.DeviceNumber,
		UserID:         leg.UserID,
		LegRole:        leg.LegRole,
		TrunkName:      leg.TrunkName,
		GatewayName:    leg.GatewayName,
		Direction:      leg.Direction,
		State:          leg.State,
		QueueAttemptID: leg.QueueAttemptID,
		QueueName:      leg.QueueName,
		RecordingID:    leg.RecordingID,
		Primary:        primary,
		StartedAt:      chTime(started, loc),
		AnsweredAt:     chTime(leg.AnsweredAt, loc),
		BridgedAt:      chTime(leg.BridgedAt, loc),
		HangupAt:       chTime(leg.HangupAt, loc),
		BillSeconds:    leg.BillSeconds,
		HangupCause:    leg.HangupCause,
		CreatedAt:      chTime(created, loc),
		UpdatedAt:      chTime(now, loc),
		Version:        chVersion(final, now),
	}
}

func (row chLegRow) toCDRLeg(loc *time.Location) CDRLeg {
	return CDRLeg{
		Node:           row.Node,
		CallID:         row.CallID,
		LegID:          row.LegID,
		Domain:         row.Domain,
		DeviceNumber:   row.DeviceNumber,
		UserID:         row.UserID,
		LegRole:        row.LegRole,
		TrunkName:      row.TrunkName,
		GatewayName:    row.GatewayName,
		Direction:      row.Direction,
		State:          row.State,
		QueueAttemptID: row.QueueAttemptID,
		QueueName:      row.QueueName,
		RecordingID:    row.RecordingID,
		Primary:        row.Primary != 0,
		StartedAt:      chParseTime(row.StartedAt, loc),
		AnsweredAt:     chParseTime(row.AnsweredAt, loc),
		BridgedAt:      chParseTime(row.BridgedAt, loc),
		HangupAt:       chParseTime(row.HangupAt, loc),
		BillSeconds:    row.BillSeconds,
		HangupCause:    row.HangupCause,
		CreatedAt:      chParseTime(row.CreatedAt, loc),
		UpdatedAt:      chParseTime(row.UpdatedAt, loc),
	}
}

type chQueueAttemptRow struct {
	ID                        string    `gorm:"column:id"`
	Domain                    string    `gorm:"column:domain"`
	Node                      string    `gorm:"column:node"`
	CallID                    string    `gorm:"column:call_id"`
	QueueName                 string    `gorm:"column:queue_name"`
	EnqueuedAt                time.Time `gorm:"column:enqueued_at"`
	DequeuedAt                time.Time `gorm:"column:dequeued_at"`
	WaitSeconds               int64     `gorm:"column:wait_seconds"`
	MaxWaitSeconds            int64     `gorm:"column:max_wait_seconds"`
	ServiceLevelTargetSeconds int64     `gorm:"column:service_level_target_seconds"`
	Result                    string    `gorm:"column:result"`
	AnsweredLegID             string    `gorm:"column:answered_leg_id"`
	AnsweredDeviceNumber      string    `gorm:"column:answered_device_number"`
	AnsweredUserID            uint64    `gorm:"column:answered_user_id"`
	Finished                  uint8     `gorm:"column:finished"`
	FinalizedAt               time.Time `gorm:"column:finalized_at"`
	CreatedAt                 time.Time `gorm:"column:created_at;autoCreateTime:false;autoUpdateTime:false"`
	UpdatedAt                 time.Time `gorm:"column:updated_at;autoCreateTime:false;autoUpdateTime:false"`
	Version                   uint64    `gorm:"column:version"`
}

func (chQueueAttemptRow) TableName() string { return "cdr_queue_attempts" }

func chQueueAttemptRowFromRecord(record cdr.QueueAttemptRecord, now time.Time, loc *time.Location) chQueueAttemptRow {
	enqueued := timebase.In(record.EnqueuedAt)
	created := enqueued
	if created.IsZero() {
		created = now
	}
	finalized := time.Time{}
	if record.Finished {
		finalized = now
	}
	finished := uint8(0)
	if record.Finished {
		finished = 1
	}
	return chQueueAttemptRow{
		ID:                        record.ID,
		Domain:                    normalizeFlowDomain(record.Domain),
		Node:                      record.Node,
		CallID:                    record.CallID,
		QueueName:                 record.QueueName,
		EnqueuedAt:                chTime(enqueued, loc),
		DequeuedAt:                chTime(record.DequeuedAt, loc),
		WaitSeconds:               record.WaitSeconds,
		MaxWaitSeconds:            record.MaxWaitSeconds,
		ServiceLevelTargetSeconds: record.ServiceLevelTargetSeconds,
		Result:                    record.Result,
		AnsweredLegID:             record.AnsweredLegID,
		AnsweredDeviceNumber:      record.AnsweredDeviceNumber,
		AnsweredUserID:            record.AnsweredUserID,
		Finished:                  finished,
		FinalizedAt:               chTime(finalized, loc),
		CreatedAt:                 chTime(created, loc),
		UpdatedAt:                 chTime(now, loc),
		Version:                   chVersion(record.Finished, now),
	}
}

func (row chQueueAttemptRow) toCDRQueueAttempt(loc *time.Location) CDRQueueAttempt {
	return CDRQueueAttempt{
		ID:                        row.ID,
		Domain:                    row.Domain,
		Node:                      row.Node,
		CallID:                    row.CallID,
		QueueName:                 row.QueueName,
		EnqueuedAt:                chParseTime(row.EnqueuedAt, loc),
		DequeuedAt:                chParseTime(row.DequeuedAt, loc),
		WaitSeconds:               row.WaitSeconds,
		MaxWaitSeconds:            row.MaxWaitSeconds,
		ServiceLevelTargetSeconds: row.ServiceLevelTargetSeconds,
		Result:                    row.Result,
		AnsweredLegID:             row.AnsweredLegID,
		AnsweredDeviceNumber:      row.AnsweredDeviceNumber,
		AnsweredUserID:            row.AnsweredUserID,
		Finished:                  row.Finished != 0,
		CreatedAt:                 chParseTime(row.CreatedAt, loc),
		UpdatedAt:                 chParseTime(row.UpdatedAt, loc),
	}
}

type chFlowStepRow struct {
	ID          string    `gorm:"column:id"`
	RunID       string    `gorm:"column:run_id"`
	Domain      string    `gorm:"column:domain"`
	Node        string    `gorm:"column:node"`
	CallID      string    `gorm:"column:call_id"`
	Seq         int32     `gorm:"column:seq"`
	FlowID      string    `gorm:"column:flow_id"`
	FlowVersion int32     `gorm:"column:flow_version"`
	NodeID      string    `gorm:"column:node_id"`
	Title       string    `gorm:"column:title"`
	Runnable    string    `gorm:"column:runnable"`
	Arguments   string    `gorm:"column:arguments"`
	Result      string    `gorm:"column:result"`
	Error       string    `gorm:"column:error"`
	StartedAt   time.Time `gorm:"column:started_at"`
	EndedAt     time.Time `gorm:"column:ended_at"`
	Version     uint64    `gorm:"column:version"`
}

func (chFlowStepRow) TableName() string { return "flow_run_steps" }

func chFlowStepRowFromRecord(record cdr.FlowRecord, now time.Time, loc *time.Location) chFlowStepRow {
	started := timebase.In(record.StartedAt)
	ended := timebase.In(record.EndedAt)
	version := uint64(ended.UnixMicro())
	if version == 0 {
		version = chVersion(false, now)
	}
	return chFlowStepRow{
		ID:          record.ExecID,
		RunID:       record.RunID,
		Domain:      normalizeFlowDomain(record.Domain),
		Node:        record.Node,
		CallID:      record.CallID,
		Seq:         int32(record.Seq),
		FlowID:      record.FlowID,
		FlowVersion: int32(record.FlowVersion),
		NodeID:      record.FlowNodeID,
		Title:       record.Title,
		Runnable:    record.Runnable,
		Arguments:   record.Arguments,
		Result:      record.Result,
		Error:       record.Error,
		StartedAt:   chTime(started, loc),
		EndedAt:     chTime(ended, loc),
		Version:     version,
	}
}

// chCreateChunk inserts one ClickHouse batch through a single GORM Create
// call. The GORM ClickHouse driver creates a prepared batch and flushes it on
// the implicit transaction commit, so chunking must be done with independent
// Create calls rather than CreateInBatches (which keeps one outer transaction
// and overwrites the pending batch between chunks).
func chCreateChunk[T any](ctx context.Context, db *gorm.DB, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	return db.WithContext(ctx).Create(&rows).Error
}

const chInsertChunkSize = 500

func chCreateRows[T any](ctx context.Context, db *gorm.DB, rows []T) error {
	for start := 0; start < len(rows); start += chInsertChunkSize {
		end := start + chInsertChunkSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := chCreateChunk(ctx, db, rows[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (r *clickhouseCDRBackend) reportLookback() time.Duration {
	if r.maxCallLookback > 0 {
		return r.maxCallLookback
	}
	return defaultMaxCallLookback
}

func (r *clickhouseCDRBackend) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	if record.ExecID == "" {
		return fmt.Errorf("insert flow run step: missing exec_id")
	}
	return r.InsertFlows(ctx, []cdr.FlowRecord{record})
}

func (r *clickhouseCDRBackend) InsertFlows(ctx context.Context, records []cdr.FlowRecord) error {
	if len(records) == 0 {
		return nil
	}
	now := timebase.Now()
	index := make(map[string]int, len(records))
	rows := make([]chFlowStepRow, 0, len(records))
	for _, record := range records {
		if record.ExecID == "" {
			return fmt.Errorf("insert flow run step: missing exec_id")
		}
		row := chFlowStepRowFromRecord(record, now, r.loc)
		if pos, ok := index[row.ID]; ok {
			rows[pos] = row
			continue
		}
		index[row.ID] = len(rows)
		rows = append(rows, row)
	}
	if err := chCreateRows(ctx, r.ch, rows); err != nil {
		return fmt.Errorf("insert %d flow run steps: %w", len(rows), err)
	}
	return nil
}

func (r *clickhouseCDRBackend) UpsertCall(ctx context.Context, call cdr.CallRecord, legs []cdr.LegRecord) error {
	return r.UpsertCalls(ctx, []cdr.Record{{Call: call, Legs: legs}})
}

func (r *clickhouseCDRBackend) UpsertRecord(ctx context.Context, record cdr.Record) error {
	return r.UpsertCalls(ctx, []cdr.Record{record})
}

func (r *clickhouseCDRBackend) UpsertCalls(ctx context.Context, records []cdr.Record) error {
	if len(records) == 0 {
		return nil
	}
	keys := make([]string, 0, len(records))
	for _, record := range records {
		keys = append(keys, record.Call.Node+"\x00"+record.Call.CallID)
	}
	unlock := r.locks.lock(keys)
	defer unlock()
	now := timebase.Now()
	callIndex := make(map[string]int, len(records))
	callRows := make([]chCallRow, 0, len(records))
	legIndex := make(map[string]int)
	legRows := make([]chLegRow, 0)
	for _, record := range records {
		final := record.Final || record.Call.State == "ended"
		callKey := record.Call.Node + "\x00" + record.Call.CallID
		callRow := chCallRowFromRecord(record.Call, final, now, r.loc)
		if pos, ok := callIndex[callKey]; ok {
			if callRows[pos].Version&chFinalVersionBit != 0 && !final {
				continue
			}
			callRows[pos] = callRow
		} else {
			callIndex[callKey] = len(callRows)
			callRows = append(callRows, callRow)
		}
		for _, leg := range record.Legs {
			if leg.Node == "" || leg.LegID == "" {
				continue
			}
			if normalizeFlowDomain(leg.Domain) == "" {
				leg.Domain = record.Call.Domain
			}
			legKey := leg.Node + "\x00" + leg.LegID
			legRow := chLegRowFromRecord(leg, final, now, r.loc)
			if pos, ok := legIndex[legKey]; ok {
				if legRows[pos].Version&chFinalVersionBit != 0 && !final {
					continue
				}
				legRows[pos] = legRow
			} else {
				legIndex[legKey] = len(legRows)
				legRows = append(legRows, legRow)
			}
		}
	}
	if len(legRows) > 0 {
		if err := chCreateRows(ctx, r.ch, legRows); err != nil {
			return fmt.Errorf("upsert cdr legs: %w", err)
		}
	}
	if len(callRows) > 0 {
		if err := chCreateRows(ctx, r.ch, callRows); err != nil {
			return fmt.Errorf("upsert cdr calls: %w", err)
		}
	}
	if r.db != nil {
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return markCDRRecordsDirtyTx(tx, records)
		}); err != nil {
			return fmt.Errorf("mark cdr report dirty: %w", err)
		}
	}
	return nil
}

func (r *clickhouseCDRBackend) UpdateLegRecording(ctx context.Context, node, legID, recordingID string) error {
	var current chLegRow
	err := r.ch.WithContext(ctx).Raw(
		"SELECT * FROM cdr_legs FINAL WHERE node = ? AND leg_id = ? ORDER BY version DESC LIMIT 1",
		node, legID,
	).Scan(&current).Error
	if err != nil {
		return fmt.Errorf("load cdr leg %s: %w", legID, err)
	}
	if current.CallID == "" {
		return nil
	}
	unlock := r.locks.lock([]string{node + "\x00" + current.CallID})
	defer unlock()
	now := timebase.Now()
	current.RecordingID = recordingID
	current.UpdatedAt = chTime(now, r.loc)
	current.Version = chNextVersion(current.Version, current.Version&chFinalVersionBit != 0, now)
	if err := r.ch.WithContext(ctx).Create(&current).Error; err != nil {
		return fmt.Errorf("update cdr leg recording %s: %w", legID, err)
	}
	return nil
}

func (r *clickhouseCDRBackend) UpsertQueueAttempt(ctx context.Context, record cdr.QueueAttemptRecord) error {
	return r.UpsertQueueAttempts(ctx, []cdr.QueueAttemptRecord{record})
}

func (r *clickhouseCDRBackend) UpsertQueueAttempts(ctx context.Context, records []cdr.QueueAttemptRecord) error {
	if len(records) == 0 {
		return nil
	}
	keys := make([]string, 0, len(records))
	for _, record := range records {
		if record.Node != "" && record.CallID != "" {
			keys = append(keys, record.Node+"\x00"+record.CallID)
		}
	}
	unlock := r.locks.lock(keys)
	defer unlock()
	now := timebase.Now()
	index := make(map[string]int, len(records))
	rows := make([]chQueueAttemptRow, 0, len(records))
	rowRecords := make([]cdr.QueueAttemptRecord, 0, len(records))
	for _, record := range records {
		row := chQueueAttemptRowFromRecord(record, now, r.loc)
		if pos, ok := index[record.ID]; ok {
			if rows[pos].Version&chFinalVersionBit != 0 && !record.Finished {
				continue
			}
			rows[pos] = row
			rowRecords[pos] = record
			continue
		}
		index[record.ID] = len(rows)
		rows = append(rows, row)
		rowRecords = append(rowRecords, record)
	}
	if err := chCreateRows(ctx, r.ch, rows); err != nil {
		return fmt.Errorf("upsert cdr queue attempts: %w", err)
	}
	if r.db != nil {
		modelRows := make([]model.CDRQueueAttempt, 0, len(rowRecords))
		for _, record := range rowRecords {
			modelRows = append(modelRows, model.CDRQueueAttempt{
				ID: record.ID, Domain: normalizeFlowDomain(record.Domain),
				EnqueuedAt: timebase.In(record.EnqueuedAt), Finished: record.Finished,
			})
		}
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return markQueueAttemptsDirtyTx(tx, modelRows)
		}); err != nil {
			return fmt.Errorf("mark queue report dirty: %w", err)
		}
	}
	return nil
}

func chTimeCondition(column string, from, to time.Time) (string, []any) {
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 2)
	if !from.IsZero() {
		clauses = append(clauses, column+" >= ?")
		args = append(args, from)
	}
	if !to.IsZero() {
		clauses = append(clauses, column+" < ?")
		args = append(args, to)
	}
	return strings.Join(clauses, " AND "), args
}

func chCallBounds(startedAt, hangupAt time.Time, loc *time.Location) (time.Time, time.Time) {
	if startedAt.IsZero() {
		return time.Time{}, time.Time{}
	}
	if loc == nil {
		loc = time.Local
	}
	from := startedAt.In(loc).Add(-time.Minute)
	end := hangupAt
	if end.IsZero() {
		end = time.Now().In(loc)
	}
	if end.Before(startedAt) {
		end = startedAt
	}
	return from, end.Add(24 * time.Hour)
}
