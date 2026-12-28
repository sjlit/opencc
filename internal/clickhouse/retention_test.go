package clickhouse

import (
	"testing"
	"time"
)

func TestPartitionExpiryUsesLocalCalendarAndGrace(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	nowBefore := time.Date(2025, 3, 7, 23, 59, 59, 0, loc)
	nowAt := time.Date(2025, 3, 8, 0, 0, 0, 0, loc)
	if partitionExpired("202001", nowBefore, 5, 35*24*time.Hour, loc) {
		t.Fatal("partition expired before grace boundary")
	}
	if !partitionExpired("202001", nowAt, 5, 35*24*time.Hour, loc) {
		t.Fatal("partition should expire at grace boundary")
	}
}
