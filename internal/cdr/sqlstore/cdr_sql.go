package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/reportstate"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// UpsertCallAnnotation is a no-op for the SQL backend: disposition filters
// join call_dispositions directly because both tables live in the same
// primary database.
func (r *Backend) UpsertCallAnnotation(context.Context, CallDisposition) error {
	return nil
}

func (r *Backend) transaction(ctx context.Context, fn func(*gorm.DB) error) error {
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

func (r *Backend) InsertFlow(ctx context.Context, record cdr.FlowRecord) error {
	if record.ExecID == "" {
		return fmt.Errorf("insert flow run step: missing exec_id")
	}
	row := flowRunStepRow(record)
	if err := r.db.WithContext(ctx).Clauses(flowRunStepInsertClause()).Create(&row).Error; err != nil {
		return fmt.Errorf("insert flow run step %s/%s: %w", record.CallID, record.FlowNodeID, mapCDRWriteError(err))
	}
	return nil
}

// mapCDRWriteError translates driver-specific permanent data errors into the
// pipeline's driver-neutral permanent error sentinel.
func mapCDRWriteError(err error) error {
	if err == nil {
		return nil
	}
	var mysqlErr *mysqldriver.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1048, 1264, 1292, 1366, 1406:
			return fmt.Errorf("%w: %w", cdr.ErrPermanent, err)
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Data exceptions (22xxx) and integrity constraint violations (23xxx)
		// cannot be fixed by retrying the same record.
		if len(pgErr.Code) == 5 && (pgErr.Code[:2] == "22" || pgErr.Code[:2] == "23") {
			return fmt.Errorf("%w: %w", cdr.ErrPermanent, err)
		}
	}
	return err
}

func (r *Backend) InsertFlows(ctx context.Context, records []cdr.FlowRecord) error {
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
		key := fmt.Sprintf("%d\x00%s", row.CallMonth, row.ID)
		if _, ok := index[key]; ok {
			continue
		}
		index[key] = len(rows)
		rows = append(rows, row)
	}
	if err := r.db.WithContext(ctx).Clauses(flowRunStepInsertClause()).
		CreateInBatches(rows, cdrChunkSize).Error; err != nil {
		return fmt.Errorf("insert %d flow run steps: %w", len(rows), mapCDRWriteError(err))
	}
	return nil
}

func flowRunStepRow(record cdr.FlowRecord) model.FlowRunStep {
	monthAt := record.CallStartedAt
	if monthAt.IsZero() {
		monthAt = record.StartedAt
	}
	return model.FlowRunStep{
		ID:          record.ExecID,
		CallMonth:   timebase.MonthKey(monthAt),
		RunID:       record.RunID,
		Domain:      normalizeFlowDomain(record.Domain),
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

func flowRunStepInsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}, {Name: "call_month"}},
		DoNothing: true,
	}
}

// AppendFinalCall appends one immutable final call fact and its final legs.
func (r *Backend) AppendFinalCall(ctx context.Context, record cdr.Record) error {
	return r.AppendFinalCalls(ctx, []cdr.Record{record})
}

// AppendFinalCalls appends a batch of final calls and legs. Existing rows are
// never overwritten: duplicate deliveries are ignored by the primary key.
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
	calls, legs := finalCallRows(finalRecords)
	return r.transaction(ctx, func(tx *gorm.DB) error {
		if len(calls) > 0 {
			if err := tx.Clauses(callInsertClause()).CreateInBatches(calls, cdrChunkSize).Error; err != nil {
				return fmt.Errorf("append cdr calls: %w", err)
			}
		}
		if len(legs) > 0 {
			if err := tx.Clauses(legInsertClause()).CreateInBatches(legs, cdrChunkSize).Error; err != nil {
				return fmt.Errorf("append cdr legs: %w", err)
			}
		}
		return reportstate.MarkCDRRecordsDirtyTx(tx, finalRecords)
	})
}

func callInsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "call_month"}, {Name: "node"}, {Name: "call_id"}},
		DoNothing: true,
	}
}

func legInsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "call_month"}, {Name: "node"}, {Name: "leg_id"}},
		DoNothing: true,
	}
}

func queueAttemptInsertClause() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}, {Name: "call_month"}},
		DoNothing: true,
	}
}

// AppendFinalQueueAttempt appends one terminal queue-attempt fact.
func (r *Backend) AppendFinalQueueAttempt(ctx context.Context, record cdr.QueueAttemptRecord) error {
	return r.AppendFinalQueueAttempts(ctx, []cdr.QueueAttemptRecord{record})
}

// AppendFinalQueueAttempts appends terminal queue attempts. Existing rows are
// never overwritten.
func (r *Backend) AppendFinalQueueAttempts(ctx context.Context, records []cdr.QueueAttemptRecord) error {
	if len(records) == 0 {
		return nil
	}
	rows := finalQueueAttemptRows(records)
	if len(rows) == 0 {
		return nil
	}
	return r.transaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Clauses(queueAttemptInsertClause()).
			CreateInBatches(rows, cdrChunkSize).Error; err != nil {
			return fmt.Errorf("append cdr queue attempts: %w", err)
		}
		return reportstate.MarkQueueAttemptsDirtyTx(tx, rows)
	})
}

func finalCallRows(records []cdr.Record) ([]model.CDRCall, []model.CDRLeg) {
	callIndex := make(map[string]int, len(records))
	calls := make([]model.CDRCall, 0, len(records))
	legIndex := make(map[string]int)
	legs := make([]model.CDRLeg, 0)
	for _, record := range records {
		call := record.Call
		startedAt := timebase.In(call.StartedAt)
		month := timebase.MonthKey(startedAt)
		finalizedAt := timebase.In(record.FinalizedAt)
		if finalizedAt.IsZero() {
			finalizedAt = startedAt
		}
		row := model.CDRCall{
			CallMonth:             month,
			Node:                  call.Node,
			CallID:                call.CallID,
			Domain:                normalizeFlowDomain(call.Domain),
			Direction:             call.Direction,
			Caller:                call.Caller,
			Callee:                call.Callee,
			CallerDeviceNumber:    call.CallerDeviceNumber,
			LastAgentUserID:       call.LastAgentUserID,
			LastAgentUsername:     call.LastAgentUsername,
			LastAgentDeviceNumber: call.LastAgentDeviceNumber,
			State:                 "ended",
			EndReason:             call.EndReason,
			StartedAt:             startedAt,
			AnsweredAt:            timePtr(call.AnsweredAt),
			FirstAgentAnsweredAt:  timePtr(call.FirstAgentAnsweredAt),
			HangupAt:              timePtr(call.HangupAt),
			FinalizedAt:           timePtr(finalizedAt),
			BillSeconds:           call.BillSeconds,
			AgentTalkSeconds:      call.AgentTalkSeconds,
			TransferCount:         call.TransferCount,
			HangupCause:           call.HangupCause,
			CreatedAt:             startedAt,
			UpdatedAt:             finalizedAt,
		}
		key := fmt.Sprintf("%d\x00%s\x00%s", month, call.Node, call.CallID)
		if _, ok := callIndex[key]; ok {
			// Append-only: the first delivery of an entity wins.
		} else {
			callIndex[key] = len(calls)
			calls = append(calls, row)
		}
		for _, leg := range record.Legs {
			if leg.Node == "" || leg.LegID == "" {
				continue
			}
			domain := normalizeFlowDomain(leg.Domain)
			if domain == "" {
				domain = row.Domain
			}
			legRow := model.CDRLeg{
				CallMonth:      month,
				Node:           leg.Node,
				CallID:         leg.CallID,
				LegID:          leg.LegID,
				Domain:         domain,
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
				CreatedAt:      timebase.In(leg.StartedAt),
				UpdatedAt:      finalizedAt,
			}
			legKey := fmt.Sprintf("%d\x00%s\x00%s", month, leg.Node, leg.LegID)
			if _, ok := legIndex[legKey]; ok {
				// Append-only: duplicate deliveries never overwrite.
			} else {
				legIndex[legKey] = len(legs)
				legs = append(legs, legRow)
			}
		}
	}
	return calls, legs
}

func finalQueueAttemptRows(records []cdr.QueueAttemptRecord) []model.CDRQueueAttempt {
	index := make(map[string]int, len(records))
	result := make([]model.CDRQueueAttempt, 0, len(records))
	for _, record := range records {
		if !record.Finished || record.ID == "" {
			continue
		}
		monthAt := record.CallStartedAt
		if monthAt.IsZero() {
			monthAt = record.EnqueuedAt
		}
		month := timebase.MonthKey(monthAt)
		enqueuedAt := timebase.In(record.EnqueuedAt)
		finalizedAt := timebase.In(record.FinalizedAt)
		if finalizedAt.IsZero() {
			if !record.DequeuedAt.IsZero() {
				finalizedAt = timebase.In(record.DequeuedAt)
			} else {
				finalizedAt = timebase.Now()
			}
		}
		row := model.CDRQueueAttempt{
			ID:                        record.ID,
			CallMonth:                 month,
			Domain:                    normalizeFlowDomain(record.Domain),
			Node:                      record.Node,
			CallID:                    record.CallID,
			QueueName:                 record.QueueName,
			EnqueuedAt:                enqueuedAt,
			DequeuedAt:                timePtr(record.DequeuedAt),
			WaitSeconds:               record.WaitSeconds,
			MaxWaitSeconds:            record.MaxWaitSeconds,
			ServiceLevelTargetSeconds: record.ServiceLevelTargetSeconds,
			Result:                    record.Result,
			AnsweredLegID:             nullableString(record.AnsweredLegID),
			AnsweredDeviceNumber:      record.AnsweredDeviceNumber,
			AnsweredUserID:            record.AnsweredUserID,
			Finished:                  true,
			FinalizedAt:               timePtr(finalizedAt),
			CreatedAt:                 enqueuedAt,
			UpdatedAt:                 finalizedAt,
		}
		key := fmt.Sprintf("%d\x00%s", month, record.ID)
		if _, ok := index[key]; ok {
			continue
		}
		index[key] = len(result)
		result = append(result, row)
	}
	return result
}
