// Package reportstate owns the primary-database report dirty-marker protocol.
// It is shared by the control-plane store and both CDR fact backends so every
// fact write marks the same hourly report buckets dirty inside the same
// transaction semantics as before.
package reportstate

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/cdr"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

const BucketStatusDirty = "dirty"

// DirtyKey identifies one hourly report bucket affected by a fact write.
type DirtyKey struct {
	Kind   string
	Domain string
	Bucket time.Time
}

// DirtySet collects buckets to mark dirty in one transaction.
type DirtySet map[DirtyKey]struct{}

func NewDirtySet() DirtySet { return make(DirtySet) }

func (s DirtySet) Add(kind, domain string, at time.Time) {
	if s == nil || at.IsZero() {
		return
	}
	domain = tenantdomain.Normalize(domain)
	if domain == "" {
		return
	}
	s[DirtyKey{Kind: kind, Domain: domain, Bucket: timebase.StartOfHour(at)}] = struct{}{}
}

// MarkTx increments the revision and marks each bucket dirty.
func (s DirtySet) MarkTx(tx *gorm.DB) error {
	if len(s) == 0 {
		return nil
	}
	now := timebase.Now()
	keys := make([]DirtyKey, 0, len(s))
	for key := range s {
		if key.Kind == "" || key.Domain == "" || key.Bucket.IsZero() {
			continue
		}
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Kind != keys[j].Kind {
			return keys[i].Kind < keys[j].Kind
		}
		if keys[i].Domain != keys[j].Domain {
			return keys[i].Domain < keys[j].Domain
		}
		return keys[i].Bucket.Before(keys[j].Bucket)
	})
	for _, key := range keys {
		bucket := timebase.StartOfHour(key.Bucket)
		err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "kind"}, {Name: "domain"}, {Name: "bucket_start"},
			},
			DoUpdates: clause.Assignments(map[string]any{
				"revision":   gorm.Expr("report_buckets.revision + 1"),
				"status":     BucketStatusDirty,
				"updated_at": now,
			}),
		}).Create(&model.ReportBucket{
			Kind:        key.Kind,
			Domain:      key.Domain,
			BucketStart: bucket,
			Status:      BucketStatusDirty,
			Revision:    1,
			UpdatedAt:   now,
		}).Error
		if err != nil {
			return fmt.Errorf("mark report bucket dirty %s/%s/%s: %w", key.Kind, key.Domain, timebase.Format(bucket), err)
		}
	}
	return nil
}

func finalCDRRecord(record cdr.Record) bool {
	return record.Final || strings.EqualFold(strings.TrimSpace(record.Call.State), "ended")
}

// MarkCDRRecordsDirtyTx records dirty report buckets for final CDR snapshots.
func MarkCDRRecordsDirtyTx(tx *gorm.DB, records []cdr.Record) error {
	marks := NewDirtySet()
	for _, record := range records {
		if !finalCDRRecord(record) {
			continue
		}
		domain := tenantdomain.Normalize(record.Call.Domain)
		if domain == "" {
			for _, leg := range record.Legs {
				if d := tenantdomain.Normalize(leg.Domain); d != "" {
					domain = d
					break
				}
			}
		}
		if domain == "" {
			continue
		}
		if !record.Call.StartedAt.IsZero() {
			marks.Add(model.ReportKindCalls, domain, record.Call.StartedAt)
		}
		for _, leg := range record.Legs {
			if leg.UserID == 0 || !strings.EqualFold(strings.TrimSpace(leg.LegRole), "agent") {
				continue
			}
			if strings.TrimSpace(leg.QueueAttemptID) == "" && strings.TrimSpace(leg.QueueName) == "" {
				continue
			}
			legDomain := tenantdomain.Normalize(leg.Domain)
			if legDomain == "" {
				legDomain = domain
			}
			if !leg.StartedAt.IsZero() {
				marks.Add(model.ReportKindAgentActivity, legDomain, leg.StartedAt)
			}
		}
	}
	return marks.MarkTx(tx)
}

// MarkQueueAttemptsDirtyTx records dirty report buckets for finished queue
// attempts.
func MarkQueueAttemptsDirtyTx(tx *gorm.DB, rows []model.CDRQueueAttempt) error {
	marks := NewDirtySet()
	for _, row := range rows {
		if !row.Finished {
			continue
		}
		marks.Add(model.ReportKindQueues, row.Domain, row.EnqueuedAt)
	}
	return marks.MarkTx(tx)
}

// MarkAgentIntervalStartTx marks the bucket touched by one agent interval.
func MarkAgentIntervalStartTx(tx *gorm.DB, domain string, startedAt time.Time) error {
	marks := NewDirtySet()
	marks.Add(model.ReportKindAgentState, domain, startedAt)
	return marks.MarkTx(tx)
}

// MarkAgentIntervalRangeTx marks every hour touched by an agent interval.
func MarkAgentIntervalRangeTx(tx *gorm.DB, domain string, startedAt, endedAt time.Time) error {
	marks := NewDirtySet()
	marks.Add(model.ReportKindAgentState, domain, startedAt)
	end := endedAt
	if end.IsZero() || !end.After(startedAt) {
		end = startedAt
	}
	for cursor := timebase.StartOfHour(startedAt); !cursor.After(timebase.StartOfHour(end)); cursor = timebase.NextHour(cursor) {
		marks.Add(model.ReportKindAgentState, domain, cursor)
	}
	return marks.MarkTx(tx)
}
