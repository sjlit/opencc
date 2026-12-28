package chstore

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
)

type chReportRollupRow struct {
	BucketMonth uint32    `gorm:"column:bucket_month"`
	Domain      string    `gorm:"column:domain"`
	Kind        string    `gorm:"column:kind"`
	BucketStart time.Time `gorm:"column:bucket_start"`
	Version     uint64    `gorm:"column:version"`
	Payload     string    `gorm:"column:payload"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
}

func (chReportRollupRow) TableName() string { return "report_bucket_rollups" }

func (r *Backend) upsertReportRollupBucket(
	ctx context.Context,
	kind, domain string,
	bucketStart time.Time,
	version uint64,
	payload any,
) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode report rollup bucket: %w", err)
	}
	if version == 0 {
		version = 1
	}
	now := timebase.Now()
	row := chReportRollupRow{
		BucketMonth: uint32(timebase.MonthKey(timebase.StartOfHour(bucketStart))),
		Domain:      normalizeFlowDomain(domain),
		Kind:        kind,
		BucketStart: chTime(timebase.StartOfHour(bucketStart), r.loc),
		Version:     version,
		Payload:     string(data),
		UpdatedAt:   chTime(now, r.loc),
	}
	if err := chCreateRows(ctx, r.ch, []chReportRollupRow{row}); err != nil {
		return fmt.Errorf("upsert report rollup bucket %s/%s: %w", kind, domain, err)
	}
	return nil
}

func (r *Backend) forEachReportRollupBucket(
	ctx context.Context,
	kind, domain string,
	from, to time.Time,
	fn func(bucketStart time.Time, payload string) error,
) error {
	if !from.Before(to) {
		return nil
	}
	fromMonth := uint32(timebase.MonthKey(timebase.StartOfHour(from)))
	toMonth := uint32(timebase.MonthKey(timebase.StartOfHour(to.Add(-time.Nanosecond))))
	var rows []chReportRollupRow
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT bucket_month, domain, kind, bucket_start, version, payload, updated_at "+
			"FROM report_bucket_rollups FINAL WHERE domain = ? AND kind = ? AND bucket_month >= ? AND bucket_month <= ? "+
			"AND bucket_start >= ? AND bucket_start < ? ORDER BY bucket_start",
		normalizeFlowDomain(domain), kind, fromMonth, toMonth, from, to,
	).Scan(&rows).Error; err != nil {
		return fmt.Errorf("query %s rollup buckets: %w", kind, err)
	}
	for _, row := range rows {
		if err := fn(chParseTime(row.BucketStart, r.loc), row.Payload); err != nil {
			return err
		}
	}
	return nil
}
