//go:build load

package load

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	openccconfig "github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

// TestP316CDRWrite measures the CDR writer against the real MySQL instance.
// It paces enqueues at OPENCC_LOADTEST_CDR_RATE so the test measures sustained
// write throughput instead of the non-blocking queue's burst capacity. A
// unique node per run keeps cleanup away from real rows.
func TestP316CDRWrite(t *testing.T) {
	dsn := os.Getenv("OPENCC_LOADTEST_DSN")
	if dsn == "" {
		t.Skip("OPENCC_LOADTEST_DSN is not set")
	}
	count := envInt("OPENCC_LOADTEST_CDR_COUNT", 10000)
	if count <= 0 {
		count = 10000
	}
	rate := envInt("OPENCC_LOADTEST_CDR_RATE", 1000)
	if rate <= 0 {
		rate = 1000
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	st, err := store.Open(ctx, openccconfig.Database{
		Driver:          envOr("OPENCC_LOADTEST_DRIVER", "mysql"),
		DSN:             dsn,
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: openccconfig.Duration{Duration: time.Minute},
	})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	node := fmt.Sprintf("loadtest-cdr-%d", time.Now().UnixNano())
	domain := "loadtest.example.com"
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		for _, statement := range []string{
			"DELETE FROM cdr_legs WHERE node = ?",
			"DELETE FROM cdr_calls WHERE node = ?",
		} {
			if err := st.GORM().WithContext(cleanupCtx).Exec(statement, node).Error; err != nil {
				t.Logf("cleanup %q: %v", statement, err)
			}
		}
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	writer := cdr.NewWriter(st.CDR(), logger)
	writer.Start()
	closed := false
	defer func() {
		if closed {
			return
		}
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer flushCancel()
		_ = writer.Close(flushCtx)
	}()

	interval := time.Second / time.Duration(rate)
	if interval <= 0 {
		interval = time.Nanosecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	startedAt := time.Now().Truncate(time.Second)
	for i := 0; i < count; i++ {
		<-ticker.C
		callUUID := fmt.Sprintf("cdr-%08d", i)
		writer.Enqueue(cdr.Record{
			Call: cdr.CallRecord{
				Node:               node,
				CallID:             callUUID,
				Domain:             domain,
				Direction:          "inbound",
				Caller:             fmt.Sprintf("1%07d", i%10000000),
				Callee:             "9999",
				CallerDeviceNumber: "2000",
				State:              "ended",
				StartedAt:          startedAt,
				AnsweredAt:         startedAt.Add(time.Second),
				HangupAt:           startedAt.Add(10 * time.Second),
				BillSeconds:        9,
			},
			Legs: []cdr.LegRecord{
				{
					Node:       node,
					CallID:     callUUID,
					LegID:      callUUID + "-a",
					Domain:     domain,
					Direction:  "inbound",
					State:      "ended",
					StartedAt:  startedAt,
					AnsweredAt: startedAt.Add(time.Second),
					HangupAt:   startedAt.Add(10 * time.Second),
				},
				{
					Node:         node,
					CallID:       callUUID,
					LegID:        callUUID + "-b",
					Domain:       domain,
					DeviceNumber: "2000",
					Direction:    "outbound",
					State:        "ended",
					StartedAt:    startedAt,
					AnsweredAt:   startedAt.Add(time.Second),
					HangupAt:     startedAt.Add(10 * time.Second),
				},
			},
		})
	}
	enqueuedAt := time.Now()

	deadline := time.Now().Add(2 * time.Minute)
	var stats cdr.WriterStats
	for time.Now().Before(deadline) {
		stats = writer.Stats()
		if stats.Written+stats.Dropped >= uint64(count) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	stats = writer.Stats()
	if stats.Dropped > 0 {
		t.Fatalf("dropped %d records (offered %d/s exceeds writer capacity)", stats.Dropped, rate)
	}
	if stats.Written < uint64(count) {
		t.Fatalf("written %d/%d records (failed attempts %d)", stats.Written, count, stats.Failed)
	}

	var rows, legs int64
	if err := st.GORM().WithContext(ctx).
		Raw("SELECT COUNT(*) FROM cdr_calls WHERE node = ?", node).
		Row().Scan(&rows); err != nil {
		t.Fatalf("count cdr rows: %v", err)
	}
	if err := st.GORM().WithContext(ctx).
		Raw("SELECT COUNT(*) FROM cdr_legs WHERE node = ?", node).
		Row().Scan(&legs); err != nil {
		t.Fatalf("count cdr legs: %v", err)
	}
	if rows != int64(count) {
		t.Fatalf("cdr rows = %d, want %d", rows, count)
	}
	if legs != int64(count*2) {
		t.Fatalf("cdr legs = %d, want %d", legs, count*2)
	}

	drain := time.Since(enqueuedAt)
	rateWritten := float64(count) / drain.Seconds()
	t.Logf("cdr write: records=%d legs=%d offered=%d/s drain=%s drain_rate=%.0f/s failed_attempts=%d",
		rows, legs, rate, drain.Round(time.Millisecond), rateWritten, stats.Failed)

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer flushCancel()
	if err := writer.Close(flushCtx); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	closed = true
}
