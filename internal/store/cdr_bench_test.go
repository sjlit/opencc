package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/cdr/sqlstore"
)

func BenchmarkCDRAppendFinalCalls(b *testing.B) {
	dsn := testDSN()
	if dsn == "" {
		b.Skip("OPENCC_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st, err := Open(ctx, testDatabase(dsn))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	sqlBackend := sqlstore.New(st.GORM(), time.Hour)
	if err := sqlBackend.Migrate(ctx, time.Now()); err != nil {
		b.Fatal(err)
	}
	st.AttachCDRBackend("sql", sqlBackend)
	repo := st.CDR()
	node := fmt.Sprintf("cdr-bench-%d", time.Now().UnixNano())
	b.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		testExec(b, st, cleanupCtx, "DELETE FROM cdr_legs WHERE node = ?", node)
		testExec(b, st, cleanupCtx, "DELETE FROM cdr_calls WHERE node = ?", node)
	})

	for _, size := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("batch_%d", size), func(b *testing.B) {
			b.ReportAllocs()
			records := make([]cdr.Record, size)
			for i := range records {
				callUUID := fmt.Sprintf("bench-%d", i)
				records[i] = cdr.Record{
					Call: cdr.CallRecord{
						Node:      node,
						CallID:    callUUID,
						Domain:    "bench.example.com",
						State:     "completed",
						StartedAt: time.Unix(1700000000, 0),
					},
					Legs: []cdr.LegRecord{{
						Node:      node,
						CallID:    callUUID,
						LegID:     callUUID + "-leg",
						State:     "ended",
						StartedAt: time.Unix(1700000000, 0),
					}},
				}
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := repo.AppendFinalCalls(ctx, records); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
