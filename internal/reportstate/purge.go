package reportstate

import (
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

func PurgeKindBeforeTx(tx *gorm.DB, kind string, cutoffBucket, now time.Time) error {
	cutoffBucket = timebase.StartOfHour(cutoffBucket)
	var rollups []any
	switch kind {
	case model.ReportKindCalls:
		rollups = []any{&model.ReportCallRollup{}}
	case model.ReportKindQueues:
		rollups = []any{&model.ReportQueueRollup{}}
	case model.ReportKindAgentState:
		rollups = []any{&model.ReportAgentStateRollup{}}
	case model.ReportKindAgentActivity:
		rollups = []any{&model.ReportAgentActivityRollup{}}
	default:
		return fmt.Errorf("unknown report kind %q", kind)
	}
	for _, rollup := range rollups {
		if err := tx.Where("bucket_start < ?", cutoffBucket).Delete(rollup).Error; err != nil {
			return fmt.Errorf("purge report rollups %s: %w", kind, err)
		}
	}
	if err := tx.Where("kind = ? AND bucket_start < ?", kind, cutoffBucket).
		Delete(&model.ReportBucket{}).Error; err != nil {
		return fmt.Errorf("purge report buckets %s: %w", kind, err)
	}
	var watermarks []model.ReportWatermark
	if err := tx.Where("kind = ? AND (start_at < ? OR data_until < ? OR ensured_until < ?)",
		kind, cutoffBucket, cutoffBucket, cutoffBucket).Find(&watermarks).Error; err != nil {
		return fmt.Errorf("load report watermarks %s: %w", kind, err)
	}
	for _, wm := range watermarks {
		updates := map[string]any{"updated_at": now}
		if wm.StartAt.Before(cutoffBucket) {
			updates["start_at"] = cutoffBucket
		}
		if wm.DataUntil.Before(cutoffBucket) {
			updates["data_until"] = cutoffBucket
		}
		if wm.EnsuredUntil.Before(cutoffBucket) {
			updates["ensured_until"] = cutoffBucket
		}
		if err := tx.Model(&model.ReportWatermark{}).
			Where("kind = ? AND domain = ?", kind, wm.Domain).
			Updates(updates).Error; err != nil {
			return fmt.Errorf("advance report watermark %s/%s: %w", kind, wm.Domain, err)
		}
	}
	return nil
}
