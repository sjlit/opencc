package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

func finalCDRRecord(record cdr.Record) bool {
	return record.Final || strings.EqualFold(strings.TrimSpace(record.Call.State), "ended")
}

func reportDomain(raw string) string {
	return normalizeFlowDomain(raw)
}

// markCDRRecordsDirtyTx records dirty report buckets for final CDR snapshots
// and maintains the answered-call attribution used by agent reports.
func markCDRRecordsDirtyTx(tx *gorm.DB, records []cdr.Record) error {
	marks := make(map[reportDirtyKey]struct{})
	for _, record := range records {
		if !finalCDRRecord(record) {
			continue
		}
		domain := reportDomain(record.Call.Domain)
		if domain == "" {
			for _, leg := range record.Legs {
				if d := reportDomain(leg.Domain); d != "" {
					domain = d
					break
				}
			}
		}
		if domain == "" {
			continue
		}
		if !record.Call.StartedAt.IsZero() {
			addReportMark(marks, model.ReportKindCalls, domain, record.Call.StartedAt)
		}
		for _, leg := range record.Legs {
			if leg.UserID == 0 || !strings.EqualFold(strings.TrimSpace(leg.LegRole), "agent") {
				continue
			}
			if strings.TrimSpace(leg.QueueAttemptID) == "" && strings.TrimSpace(leg.QueueName) == "" {
				continue
			}
			legDomain := reportDomain(leg.Domain)
			if legDomain == "" {
				legDomain = domain
			}
			if !leg.StartedAt.IsZero() {
				addReportMark(marks, model.ReportKindAgentActivity, legDomain, leg.StartedAt)
			}
		}
		if err := syncAnsweredCallsTx(tx, record, domain, marks); err != nil {
			return err
		}
	}
	return markReportBucketsDirty(tx, marks)
}

func syncAnsweredCallsTx(
	tx *gorm.DB,
	record cdr.Record,
	callDomain string,
	marks map[reportDirtyKey]struct{},
) error {
	type answerKey struct {
		domain string
		userID uint64
		callID string
	}
	byKey := make(map[answerKey]time.Time)
	for _, leg := range record.Legs {
		if !strings.EqualFold(strings.TrimSpace(leg.LegRole), "agent") || leg.UserID == 0 || leg.CallID == "" {
			continue
		}
		if strings.TrimSpace(leg.QueueAttemptID) == "" && strings.TrimSpace(leg.QueueName) == "" {
			continue
		}
		if leg.AnsweredAt.IsZero() {
			continue
		}
		domain := reportDomain(leg.Domain)
		if domain == "" {
			domain = callDomain
		}
		at := leg.StartedAt
		if at.IsZero() {
			at = leg.AnsweredAt
		}
		if at.IsZero() || domain == "" {
			continue
		}
		key := answerKey{domain: domain, userID: leg.UserID, callID: leg.CallID}
		bucket := timebase.StartOfHour(at)
		existing, ok := byKey[key]
		if !ok || bucket.Before(existing) {
			byKey[key] = bucket
		}
	}
	now := timebase.Now()
	for key, bucket := range byKey {
		var existing model.ReportAnsweredCall
		err := tx.Where("domain = ? AND user_id = ? AND call_id = ?", key.domain, key.userID, key.callID).
			First(&existing).Error
		switch {
		case err == nil:
			if !bucket.Before(timebase.In(existing.BucketStart)) {
				continue
			}
			addReportMark(marks, model.ReportKindAgentActivity, key.domain, existing.BucketStart)
			if err := tx.Model(&model.ReportAnsweredCall{}).
				Where("domain = ? AND user_id = ? AND call_id = ?", key.domain, key.userID, key.callID).
				Updates(map[string]any{"bucket_start": bucket, "updated_at": now}).Error; err != nil {
				return fmt.Errorf("update answered call attribution: %w", err)
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			row := model.ReportAnsweredCall{
				Domain:      key.domain,
				UserID:      key.userID,
				CallID:      key.callID,
				BucketStart: bucket,
				UpdatedAt:   now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("create answered call attribution: %w", err)
			}
		default:
			return fmt.Errorf("load answered call attribution: %w", err)
		}
	}
	return nil
}

func markQueueAttemptsDirtyTx(tx *gorm.DB, rows []model.CDRQueueAttempt) error {
	marks := make(map[reportDirtyKey]struct{})
	for _, row := range rows {
		if !row.Finished {
			continue
		}
		addReportMark(marks, model.ReportKindQueues, row.Domain, row.EnqueuedAt)
	}
	return markReportBucketsDirty(tx, marks)
}

func markAgentIntervalStartTx(tx *gorm.DB, domain string, startedAt time.Time) error {
	marks := make(map[reportDirtyKey]struct{})
	addReportMark(marks, model.ReportKindAgentState, domain, startedAt)
	return markReportBucketsDirty(tx, marks)
}

func markAgentIntervalRangeTx(tx *gorm.DB, domain string, startedAt, endedAt time.Time) error {
	marks := make(map[reportDirtyKey]struct{})
	addReportMark(marks, model.ReportKindAgentState, domain, startedAt)
	end := endedAt
	if end.IsZero() || !end.After(startedAt) {
		end = startedAt
	}
	// Mark every hour touched by the interval. The last hour containing the
	// interval end is included because an interval ending exactly at an hour
	// boundary does not overlap the following bucket.
	for cursor := timebase.StartOfHour(startedAt); !cursor.After(timebase.StartOfHour(end)); cursor = timebase.NextHour(cursor) {
		addReportMark(marks, model.ReportKindAgentState, domain, cursor)
	}
	return markReportBucketsDirty(tx, marks)
}
