package clickhouse

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// DroppedPartition describes one expired monthly partition removed by
// DropExpiredPartitions.
type DroppedPartition struct {
	Table     string
	Partition string
}

// DropExpiredPartitions removes whole monthly partitions whose latest possible
// event timestamp is older than retentionYears plus grace. Final deletion is
// kept at partition granularity so it is cheap, atomic and auditable.
func DropExpiredPartitions(
	ctx context.Context,
	db *gorm.DB,
	database, timezone string,
	now time.Time,
	retentionYears int,
	grace time.Duration,
) ([]DroppedPartition, error) {
	if db == nil {
		return nil, ErrNotConfigured
	}
	if retentionYears <= 0 {
		return nil, nil
	}
	if grace < 0 {
		return nil, fmt.Errorf("retention grace must not be negative")
	}
	loc, err := checkTimezone(timezone)
	if err != nil {
		return nil, err
	}
	now = now.In(loc)
	dropped := make([]DroppedPartition, 0)
	for _, table := range FactTables {
		var rows []struct {
			Partition string `gorm:"column:partition"`
		}
		if err := db.WithContext(ctx).Raw(
			`SELECT DISTINCT partition_id AS partition FROM system.parts `+
				`WHERE database = ? AND table = ? AND active = 1 ORDER BY partition_id`,
			database, table,
		).Scan(&rows).Error; err != nil {
			return dropped, fmt.Errorf("list clickhouse partitions for %s: %w", table, err)
		}
		for _, row := range rows {
			if !partitionPattern.MatchString(row.Partition) {
				continue
			}
			if !partitionExpired(row.Partition, now, retentionYears, grace, loc) {
				continue
			}
			sql := fmt.Sprintf("ALTER TABLE %s DROP PARTITION %s",
				qualifiedTable(database, table), row.Partition)
			if err := db.WithContext(ctx).Exec(sql).Error; err != nil {
				return dropped, fmt.Errorf("drop clickhouse partition %s.%s: %w", table, row.Partition, err)
			}
			dropped = append(dropped, DroppedPartition{Table: table, Partition: row.Partition})
		}
	}
	return dropped, nil
}

func partitionExpired(partition string, now time.Time, years int, grace time.Duration, loc *time.Location) bool {
	start, err := time.ParseInLocation("200601", partition, loc)
	if err != nil {
		return false
	}
	partitionEnd := start.AddDate(0, 1, 0)
	expireAt := partitionEnd.AddDate(years, 0, 0).Add(grace)
	return !expireAt.After(now.In(loc))
}
