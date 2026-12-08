package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

func BenchmarkCDRUpsertCalls(b *testing.B) {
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
	repo := st.CDR()
	node := fmt.Sprintf("cdr-bench-%d", time.Now().UnixNano())
	b.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = st.DB().ExecContext(cleanupCtx, "DELETE FROM cdr_legs WHERE node = ?", node)
		_, _ = st.DB().ExecContext(cleanupCtx, "DELETE FROM cdr_calls WHERE node = ?", node)
	})

	for _, size := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("batch_%d", size), func(b *testing.B) {
			b.ReportAllocs()
			records := make([]cdr.Record, size)
			for i := range records {
				callUUID := fmt.Sprintf("bench-%d", i)
				records[i] = cdr.Record{
					Call: cdr.CallRecord{
						Node:       node,
						CallUUID:   callUUID,
						Domain:     "bench.example.com",
						Status:     "completed",
						StartEpoch: 1700000000,
					},
					Legs: []cdr.LegRecord{{
						Node:       node,
						CallUUID:   callUUID,
						LegUUID:    callUUID + "-leg",
						Status:     "ended",
						StartEpoch: 1700000000,
					}},
				}
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := repo.UpsertCalls(ctx, records); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
