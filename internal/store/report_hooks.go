package store

import (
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

// markCDRRecordsDirtyTx records dirty report buckets for final CDR snapshots.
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
	}
	return markReportBucketsDirty(tx, marks)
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
