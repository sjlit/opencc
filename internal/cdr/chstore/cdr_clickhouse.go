package chstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/reportstate"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

const chFinalVersionBit = uint64(1) << 63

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

// chVersion encodes a deterministic event version. Real terminal facts carry
// the high bit so a synthetic "interrupted" recovery record can never
// overwrite an already-archived real final fact, regardless of its timestamp.
func chVersion(interrupted bool, at time.Time) uint64 {
	if at.IsZero() {
		at = time.Now()
	}
	micro := uint64(at.UnixMicro()) &^ chFinalVersionBit
	if !interrupted {
		micro |= chFinalVersionBit
	}
	return micro
}

type chCallRow struct {
	CallMonth             uint32    `gorm:"column:call_month"`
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

func chCallRowFromRecord(record cdr.Record, loc *time.Location) chCallRow {
	call := record.Call
	started := timebase.In(call.StartedAt)
	finalized := timebase.In(record.FinalizedAt)
	if finalized.IsZero() {
		if !call.HangupAt.IsZero() {
			finalized = timebase.In(call.HangupAt)
		} else if !started.IsZero() {
			finalized = started
		} else {
			finalized = timebase.Now()
		}
	}
	created := started
	if created.IsZero() {
		created = finalized
	}
	interrupted := call.EndReason == cdr.EndReasonInterrupted
	state := call.State
	if state == "" {
		state = "ended"
	}
	return chCallRow{
		CallMonth:             uint32(timebase.MonthKey(started)),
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
		State:                 state,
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
		UpdatedAt:             chTime(finalized, loc),
		Version:               chVersion(interrupted, finalized),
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
	CallMonth      uint32    `gorm:"column:call_month"`
	CallStartedAt  time.Time `gorm:"column:call_started_at"`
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
	Primary        uint8     `gorm:"column:is_primary"`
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

func chLegRowFromRecord(record cdr.Record, leg cdr.LegRecord, loc *time.Location) chLegRow {
	callStarted := timebase.In(record.Call.StartedAt)
	started := timebase.In(leg.StartedAt)
	finalized := timebase.In(record.FinalizedAt)
	if finalized.IsZero() {
		if !leg.HangupAt.IsZero() {
			finalized = timebase.In(leg.HangupAt)
		} else {
			finalized = started
		}
	}
	created := started
	if created.IsZero() {
		created = finalized
	}
	primary := uint8(0)
	if leg.Primary {
		primary = 1
	}
	domain := normalizeFlowDomain(leg.Domain)
	if domain == "" {
		domain = normalizeFlowDomain(record.Call.Domain)
	}
	interrupted := record.Call.EndReason == cdr.EndReasonInterrupted
	state := leg.State
	if state == "" || state == "ended" || state == "in_progress" || state == "ringing" || state == "answered" || state == "bridged" {
		state = "ended"
	}
	return chLegRow{
		CallMonth:      uint32(timebase.MonthKey(callStarted)),
		CallStartedAt:  chTime(callStarted, loc),
		Domain:         domain,
		Node:           leg.Node,
		CallID:         leg.CallID,
		LegID:          leg.LegID,
		DeviceNumber:   leg.DeviceNumber,
		UserID:         leg.UserID,
		LegRole:        leg.LegRole,
		TrunkName:      leg.TrunkName,
		GatewayName:    leg.GatewayName,
		Direction:      leg.Direction,
		State:          state,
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
		UpdatedAt:      chTime(finalized, loc),
		Version:        chVersion(interrupted, finalized),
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
	CallMonth                 uint32    `gorm:"column:call_month"`
	CallStartedAt             time.Time `gorm:"column:call_started_at"`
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

func chQueueAttemptRowFromRecord(record cdr.QueueAttemptRecord, loc *time.Location) chQueueAttemptRow {
	callStarted := timebase.In(record.CallStartedAt)
	if callStarted.IsZero() {
		callStarted = timebase.In(record.EnqueuedAt)
	}
	enqueued := timebase.In(record.EnqueuedAt)
	finalized := timebase.In(record.FinalizedAt)
	if finalized.IsZero() {
		if !record.DequeuedAt.IsZero() {
			finalized = timebase.In(record.DequeuedAt)
		} else {
			finalized = enqueued
		}
	}
	created := enqueued
	if created.IsZero() {
		created = finalized
	}
	interrupted := record.Result == cdr.ResultInterrupted
	return chQueueAttemptRow{
		CallMonth:                 uint32(timebase.MonthKey(callStarted)),
		CallStartedAt:             chTime(callStarted, loc),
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
		Finished:                  1,
		FinalizedAt:               chTime(finalized, loc),
		CreatedAt:                 chTime(created, loc),
		UpdatedAt:                 chTime(finalized, loc),
		Version:                   chVersion(interrupted, finalized),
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
	CallMonth     uint32    `gorm:"column:call_month"`
	CallStartedAt time.Time `gorm:"column:call_started_at"`
	ID            string    `gorm:"column:id"`
	RunID         string    `gorm:"column:run_id"`
	Domain        string    `gorm:"column:domain"`
	Node          string    `gorm:"column:node"`
	CallID        string    `gorm:"column:call_id"`
	Seq           int32     `gorm:"column:seq"`
	FlowID        string    `gorm:"column:flow_id"`
	FlowVersion   int32     `gorm:"column:flow_version"`
	NodeID        string    `gorm:"column:node_id"`
	Title         string    `gorm:"column:title"`
	Runnable      string    `gorm:"column:runnable"`
	Arguments     string    `gorm:"column:arguments"`
	Result        string    `gorm:"column:result"`
	Error         string    `gorm:"column:error"`
	StartedAt     time.Time `gorm:"column:started_at"`
	EndedAt       time.Time `gorm:"column:ended_at"`
	Version       uint64    `gorm:"column:version"`
}

func (chFlowStepRow) TableName() string { return "flow_run_steps" }

func chFlowStepRowFromRecord(record cdr.FlowRecord, loc *time.Location) chFlowStepRow {
	callStarted := timebase.In(record.CallStartedAt)
	if callStarted.IsZero() {
		callStarted = timebase.In(record.StartedAt)
	}
	started := timebase.In(record.StartedAt)
	ended := timebase.In(record.EndedAt)
	versionAt := ended
	if versionAt.IsZero() {
		versionAt = started
	}
	return chFlowStepRow{
		CallMonth:     uint32(timebase.MonthKey(callStarted)),
		CallStartedAt: chTime(callStarted, loc),
		ID:            record.ExecID,
		RunID:         record.RunID,
		Domain:        normalizeFlowDomain(record.Domain),
		Node:          record.Node,
		CallID:        record.CallID,
		Seq:           int32(record.Seq),
		FlowID:        record.FlowID,
		FlowVersion:   int32(record.FlowVersion),
		NodeID:        record.FlowNodeID,
		Title:         record.Title,
		Runnable:      record.Runnable,
		Arguments:     record.Arguments,
		Result:        record.Result,
		Error:         record.Error,
		StartedAt:     chTime(started, loc),
		EndedAt:       chTime(ended, loc),
		Version:       chVersion(false, versionAt),
	}
}

// chCreateChunk inserts one ClickHouse batch through a single GORM Create
// call. The GORM ClickHouse driver creates a prepared batch and flushes it on
// the implicit transaction commit, so chunking must be done with independent
// Create calls rather than CreateInBatches.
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

func (r *Backend) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	if record.ExecID == "" {
		return fmt.Errorf("insert flow run step: missing exec_id")
	}
	return r.InsertFlows(ctx, []cdr.FlowRecord{record})
}

func (r *Backend) InsertFlows(ctx context.Context, records []cdr.FlowRecord) error {
	if len(records) == 0 {
		return nil
	}
	rows := make([]chFlowStepRow, 0, len(records))
	for _, record := range records {
		if record.ExecID == "" {
			return fmt.Errorf("insert flow run step: missing exec_id")
		}
		rows = append(rows, chFlowStepRowFromRecord(record, r.loc))
	}
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, "flow\x00"+chFlowStepKey(row.CallMonth, row.ID))
	}
	unlock := r.locks.Lock(keys)
	defer unlock()

	index := make(map[string]int, len(rows))
	unique := make([]chFlowStepRow, 0, len(rows))
	for _, row := range rows {
		key := chFlowStepKey(row.CallMonth, row.ID)
		if _, ok := index[key]; ok {
			continue
		}
		index[key] = len(unique)
		unique = append(unique, row)
	}
	var err error
	unique, err = r.existingFlowsFiltered(ctx, unique)
	if err != nil {
		return fmt.Errorf("check existing flow run steps: %w", err)
	}
	if err := chCreateRows(ctx, r.ch, unique); err != nil {
		return fmt.Errorf("insert %d flow run steps: %w", len(unique), err)
	}
	return nil
}

type chAnnotationRow struct {
	CallMonth uint32    `gorm:"column:call_month"`
	Domain    string    `gorm:"column:domain"`
	Node      string    `gorm:"column:node"`
	CallID    string    `gorm:"column:call_id"`
	UserID    uint64    `gorm:"column:user_id"`
	QueueName string    `gorm:"column:queue_name"`
	Code      string    `gorm:"column:code"`
	Label     string    `gorm:"column:label"`
	Note      string    `gorm:"column:note"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
	Version   uint64    `gorm:"column:version"`
}

func (chAnnotationRow) TableName() string { return "cdr_call_annotations" }

// UpsertCallAnnotation projects the primary database disposition into the
// ClickHouse annotation table. The call month comes from the archived call so
// annotations share its retention partition. If the call has not reached the
// archive yet, ErrCDRNotFound keeps the outbox entry pending for retry.
func (r *Backend) UpsertCallAnnotation(ctx context.Context, disposition CallDisposition) error {
	domain := normalizeFlowDomain(disposition.Domain)
	var monthRow struct {
		CallMonth uint32 `gorm:"column:call_month"`
	}
	err := r.ch.WithContext(ctx).Raw(
		"SELECT call_month FROM cdr_calls FINAL WHERE domain = ? AND node = ? AND call_id = ? ORDER BY started_at DESC LIMIT 1",
		domain, disposition.Node, disposition.CallID,
	).Scan(&monthRow).Error
	if err != nil {
		return fmt.Errorf("resolve cdr call month for annotation: %w", err)
	}
	if monthRow.CallMonth == 0 {
		return ErrCDRNotFound
	}
	updatedAt := timebase.In(disposition.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = timebase.Now()
	}
	createdAt := timebase.In(disposition.CreatedAt)
	if createdAt.IsZero() {
		createdAt = updatedAt
	}
	row := chAnnotationRow{
		CallMonth: monthRow.CallMonth,
		Domain:    domain,
		Node:      disposition.Node,
		CallID:    disposition.CallID,
		UserID:    disposition.UserID,
		QueueName: disposition.QueueName,
		Code:      disposition.Code,
		Label:     disposition.Label,
		Note:      disposition.Note,
		CreatedAt: chTime(createdAt, r.loc),
		UpdatedAt: chTime(updatedAt, r.loc),
		Version:   chVersion(false, updatedAt),
	}
	if err := chCreateRows(ctx, r.ch, []chAnnotationRow{row}); err != nil {
		return fmt.Errorf("upsert cdr call annotation: %w", err)
	}
	return nil
}

func (r *Backend) AppendFinalCall(ctx context.Context, record cdr.Record) error {
	return r.AppendFinalCalls(ctx, []cdr.Record{record})
}

func (r *Backend) AppendFinalCalls(ctx context.Context, records []cdr.Record) error {
	if len(records) == 0 {
		return nil
	}
	finalRecords := make([]cdr.Record, 0, len(records))
	for _, record := range records {
		if !record.Final && record.Call.State != "ended" {
			continue
		}
		if record.Call.Node == "" || record.Call.CallID == "" {
			continue
		}
		if record.FinalizedAt.IsZero() {
			switch {
			case !record.Call.HangupAt.IsZero():
				record.FinalizedAt = record.Call.HangupAt
			case !record.Call.StartedAt.IsZero():
				record.FinalizedAt = record.Call.StartedAt
			default:
				record.FinalizedAt = timebase.Now()
			}
		}
		record.Final = true
		record.Call.State = "ended"
		finalRecords = append(finalRecords, record)
	}
	if len(finalRecords) == 0 {
		return nil
	}
	keys := make([]string, 0, len(finalRecords))
	for _, record := range finalRecords {
		keys = append(keys, record.Call.Node+"\x00"+record.Call.CallID)
	}
	unlock := r.locks.Lock(keys)
	defer unlock()

	callIndex := make(map[string]int, len(finalRecords))
	callRows := make([]chCallRow, 0, len(finalRecords))
	legIndex := make(map[string]int)
	legRows := make([]chLegRow, 0)
	for _, record := range finalRecords {
		callKey := record.Call.Node + "\x00" + record.Call.CallID
		row := chCallRowFromRecord(record, r.loc)
		if _, ok := callIndex[callKey]; ok {
			// Append-only: the first delivery of an entity wins.
		} else {
			callIndex[callKey] = len(callRows)
			callRows = append(callRows, row)
		}
		for _, leg := range record.Legs {
			if leg.Node == "" || leg.LegID == "" {
				continue
			}
			legRow := chLegRowFromRecord(record, leg, r.loc)
			legKey := fmt.Sprintf("%d\x00%s\x00%s", legRow.CallMonth, legRow.Node, legRow.LegID)
			if _, ok := legIndex[legKey]; ok {
				// Append-only: duplicate deliveries never overwrite.
			} else {
				legIndex[legKey] = len(legRows)
				legRows = append(legRows, legRow)
			}
		}
	}
	var err error
	callRows, err = r.existingCallsFiltered(ctx, callRows)
	if err != nil {
		return fmt.Errorf("check existing cdr calls: %w", err)
	}
	legRows, err = r.existingLegsFiltered(ctx, legRows)
	if err != nil {
		return fmt.Errorf("check existing cdr legs: %w", err)
	}
	if len(legRows) > 0 {
		if err := chCreateRows(ctx, r.ch, legRows); err != nil {
			return fmt.Errorf("append cdr legs: %w", err)
		}
	}
	if len(callRows) > 0 {
		if err := chCreateRows(ctx, r.ch, callRows); err != nil {
			return fmt.Errorf("append cdr calls: %w", err)
		}
	}
	if r.db != nil {
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return reportstate.MarkCDRRecordsDirtyTx(tx, finalRecords)
		}); err != nil {
			return fmt.Errorf("mark cdr report dirty: %w", err)
		}
	}
	return nil
}

func (r *Backend) AppendFinalQueueAttempt(ctx context.Context, record cdr.QueueAttemptRecord) error {
	return r.AppendFinalQueueAttempts(ctx, []cdr.QueueAttemptRecord{record})
}

func (r *Backend) AppendFinalQueueAttempts(ctx context.Context, records []cdr.QueueAttemptRecord) error {
	if len(records) == 0 {
		return nil
	}
	finalRecords := make([]cdr.QueueAttemptRecord, 0, len(records))
	for _, record := range records {
		if !record.Finished || record.ID == "" || record.CallID == "" {
			continue
		}
		if record.FinalizedAt.IsZero() {
			if !record.DequeuedAt.IsZero() {
				record.FinalizedAt = record.DequeuedAt
			} else if !record.EnqueuedAt.IsZero() {
				record.FinalizedAt = record.EnqueuedAt
			} else {
				record.FinalizedAt = timebase.Now()
			}
		}
		if record.CallStartedAt.IsZero() {
			record.CallStartedAt = record.EnqueuedAt
		}
		finalRecords = append(finalRecords, record)
	}
	if len(finalRecords) == 0 {
		return nil
	}
	keys := make([]string, 0, len(finalRecords))
	for _, record := range finalRecords {
		if record.Node != "" && record.CallID != "" {
			keys = append(keys, record.Node+"\x00"+record.CallID)
		}
	}
	unlock := r.locks.Lock(keys)
	defer unlock()

	index := make(map[string]int, len(finalRecords))
	rows := make([]chQueueAttemptRow, 0, len(finalRecords))
	modelRows := make([]model.CDRQueueAttempt, 0, len(finalRecords))
	for _, record := range finalRecords {
		row := chQueueAttemptRowFromRecord(record, r.loc)
		key := fmt.Sprintf("%d\x00%s", row.CallMonth, row.ID)
		if _, ok := index[key]; ok {
			// Append-only: duplicate deliveries never overwrite.
		} else {
			index[key] = len(rows)
			rows = append(rows, row)
		}
		modelRows = append(modelRows, model.CDRQueueAttempt{
			ID: record.ID, CallMonth: int(row.CallMonth), Domain: normalizeFlowDomain(record.Domain),
			EnqueuedAt: timebase.In(record.EnqueuedAt), Finished: true,
		})
	}
	rows, err := r.existingQueueAttemptsFiltered(ctx, rows)
	if err != nil {
		return fmt.Errorf("check existing cdr queue attempts: %w", err)
	}
	if len(rows) > 0 {
		if err := chCreateRows(ctx, r.ch, rows); err != nil {
			return fmt.Errorf("append cdr queue attempts: %w", err)
		}
	}
	if r.db != nil {
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return reportstate.MarkQueueAttemptsDirtyTx(tx, modelRows)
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
	if len(clauses) == 0 {
		return "", args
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
