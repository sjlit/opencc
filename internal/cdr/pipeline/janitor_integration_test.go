package pipeline_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/cdr/pipeline"
	"github.com/sjlit/opencc/internal/cdr/sqlstore"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type staticChannels map[string][]string

func (s staticChannels) Channels(_ context.Context, node string) ([]string, bool) {
	channels, ok := s[node]
	return channels, ok
}

func TestJanitorIntegration(t *testing.T) {
	dsn := os.Getenv("OPENCC_TEST_DSN")
	if dsn == "" {
		t.Skip("OPENCC_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	driver := strings.ToLower(strings.TrimSpace(os.Getenv("OPENCC_TEST_DRIVER")))
	if driver == "" {
		driver = "mysql"
	}
	st, err := store.OpenWithLogger(ctx, config.Database{
		Driver:          driver,
		DSN:             dsn,
		AutoMigrate:     true,
		MaxOpenConns:    2,
		MaxIdleConns:    1,
		ConnMaxLifetime: config.Duration{Duration: time.Minute},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	sqlBackend := sqlstore.New(st.GORM(), time.Hour)
	if err := sqlBackend.Migrate(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	st.AttachCDRBackend("sql", sqlBackend)

	node := "janitor-test-node"
	domain := "janitor-test.example.com"
	cleanup := func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, statement := range []string{
			"DELETE FROM cdr_legs WHERE node = ?",
			"DELETE FROM cdr_calls WHERE node = ?",
			"DELETE FROM cdr_call_checkpoints WHERE node = ?",
			"DELETE FROM cdr_queue_attempt_checkpoints WHERE node = ?",
		} {
			_ = st.GORM().WithContext(cleanupCtx).Exec(statement, node).Error
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	now := time.Now()
	writer := pipeline.NewWriter(st.CDR(), slog.New(slog.NewTextHandler(io.Discard, nil)), pipeline.WriterOptions{
		FlushInterval: 5 * time.Millisecond, FinalFlushDelay: time.Millisecond,
	})
	writer.Start()
	t.Cleanup(func() {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer flushCancel()
		_ = writer.Close(flushCtx)
	})

	for _, callID := range []string{"stale-call", "live-call"} {
		record := cdr.Record{Call: cdr.CallRecord{
			Node: node, CallID: callID, Domain: domain, State: "answered",
			StartedAt: now.Add(-3 * time.Hour), AnsweredAt: now.Add(-3*time.Hour + time.Second),
		}, Legs: []cdr.LegRecord{{
			Node: node, CallID: callID, LegID: callID + "-leg", Domain: domain,
			State: "answered", StartedAt: now.Add(-3*time.Hour + time.Second),
		}}}
		if err := st.SaveCallCheckpoint(ctx, record); err != nil {
			t.Fatal(err)
		}
	}

	janitor := pipeline.NewJanitor(pipeline.JanitorOptions{
		Checkpoints: st,
		Calls:       writer,
		Channels:    staticChannels{node: {"live-call"}},
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		StaleAfter:  2 * time.Hour,
		Interval:    time.Minute,
		Now:         func() time.Time { return now.Add(3 * time.Hour) },
	})
	result, err := janitor.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Marked != 1 || result.Live != 1 {
		t.Fatalf("unexpected janitor result: %+v", result)
	}

	deadline := time.Now().Add(2 * time.Second)
	var stale *store.CDRCallDetail
	for time.Now().Before(deadline) {
		stale, err = st.CDR().GetCall(ctx, domain, node, "stale-call")
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	if stale.Call.State != "ended" || stale.Call.EndReason != "interrupted" || stale.Call.HangupCause != cdr.CauseStaleCleanup {
		t.Fatalf("unexpected stale call: %+v", stale.Call)
	}
	if len(stale.Legs) != 1 || stale.Legs[0].State != "ended" {
		t.Fatalf("unexpected stale legs: %+v", stale.Legs)
	}

	if _, err := st.CDR().GetCall(ctx, domain, node, "live-call"); err == nil {
		t.Fatal("live call must not be archived while still active")
	}
	checkpoints, err := st.ListCallCheckpoints(ctx, []string{node})
	if err != nil {
		t.Fatal(err)
	}
	if len(checkpoints) != 1 || checkpoints[0].Call.CallID != "live-call" {
		t.Fatalf("unexpected remaining checkpoints: %+v", checkpoints)
	}
}
