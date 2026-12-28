package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/cdr/chstore"
	"github.com/sjlit/opencc/internal/clickhouse"
	"github.com/sjlit/opencc/internal/config"
)

func openClickHouseTestStore(t *testing.T, ctx context.Context) (*Store, *gorm.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("OPENCC_CH_TEST_DSN"))
	if dsn == "" {
		t.Skip("OPENCC_CH_TEST_DSN is not set")
	}
	st := openTestStore(t, ctx)
	dbName := strings.TrimSpace(os.Getenv("OPENCC_CH_TEST_DATABASE"))
	if dbName == "" {
		dbName = "opencc"
	}
	cfg := config.ClickHouse{
		DSN:             dsn,
		Database:        dbName,
		Timezone:        "Asia/Shanghai",
		Timeout:         config.Duration{Duration: 30 * time.Second},
		MaxOpenConns:    2,
		MaxIdleConns:    1,
		ConnMaxLifetime: config.Duration{Duration: time.Minute},
	}
	chDB, _, err := clickhouse.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open clickhouse test backend: %v", err)
	}
	backend, err := chstore.New(st.GORM(), chDB, cfg.Database, cfg.Timezone, time.Hour)
	if err != nil {
		t.Fatalf("create clickhouse cdr backend: %v", err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	if err := backend.Migrate(ctx, time.Now()); err != nil {
		t.Fatalf("migrate clickhouse cdr: %v", err)
	}
	st.AttachCDRBackend("clickhouse", backend)
	return st, chDB
}

func TestClickHouseCDRFinalFactsContract(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	st, chDB := openClickHouseTestStore(t, ctx)
	repo := st.CDR()

	suffix := time.Now().UnixNano()
	node := fmt.Sprintf("ch-test-%d", suffix)
	domain := fmt.Sprintf("chc-%d.example.com", suffix)
	callID := "ch-call-1"
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		for _, table := range []string{"cdr_calls", "cdr_legs", "cdr_queue_attempts", "flow_run_steps", "cdr_call_annotations"} {
			_ = chDB.WithContext(cleanupCtx).Exec("ALTER TABLE "+table+" DELETE WHERE node = ?", node).Error
			_ = chDB.WithContext(cleanupCtx).Exec("ALTER TABLE "+table+" DELETE WHERE domain = ?", domain).Error
		}
		for _, table := range []string{"report_buckets", "report_watermarks", "report_call_rollups", "report_queue_rollups", "report_agent_state_rollups", "report_agent_activity_rollups"} {
			_ = st.GORM().WithContext(cleanupCtx).Exec("DELETE FROM "+table+" WHERE domain = ?", domain).Error
		}
	})

	started := time.Date(2026, 1, 31, 23, 59, 30, 0, time.Local)
	record := finalCallRecord(node, callID, domain, started)
	record.Call.Caller = "original"
	if err := repo.AppendFinalCall(ctx, record); err != nil {
		t.Fatal(err)
	}
	// Repeated delivery of the same final fact is idempotent.
	if err := repo.AppendFinalCall(ctx, record); err != nil {
		t.Fatal(err)
	}

	// A later interrupted recovery record must not supersede a real terminal fact.
	progress := record
	progress.Final = false
	progress.Call.State = "active"
	progress.Call.Caller = "interrupted"
	interrupted := cdr.InterruptedRecord(progress, record.FinalizedAt.Add(time.Hour), cdr.CauseProcessRestart)
	if err := repo.AppendFinalCall(ctx, interrupted); err != nil {
		t.Fatal(err)
	}

	detail, err := repo.GetCall(ctx, domain, node, callID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.Caller != "original" || detail.Call.EndReason != "normal" {
		t.Fatalf("final fact was overwritten: %+v", detail.Call)
	}
	if len(detail.Legs) != 1 || detail.Legs[0].LegID != callID+"-leg-agent" {
		t.Fatalf("legs = %+v", detail.Legs)
	}

	// Queue attempt and flow step occur after midnight in February but must
	// remain attached to the call's January call_month.
	enqueued := time.Date(2026, 2, 1, 0, 0, 10, 0, time.Local)
	attempt := cdr.QueueAttemptRecord{
		ID: "ch-attempt-1", Domain: domain, Node: node, CallID: callID,
		QueueName: "support", CallStartedAt: started, EnqueuedAt: enqueued,
		DequeuedAt: enqueued.Add(5 * time.Second), WaitSeconds: 5,
		Result: "answered", Finished: true, FinalizedAt: enqueued.Add(5 * time.Second),
	}
	if err := repo.AppendFinalQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := repo.InsertFlow(ctx, cdr.FlowRecord{
		Domain: domain, CallStartedAt: started, Node: node, CallID: callID,
		ExecID: "ch-exec-1", RunID: "ch-run", Seq: 1, FlowID: "default", FlowVersion: 1,
		FlowNodeID: "menu", Title: "menu", Runnable: "menu", Result: "ok",
		StartedAt: enqueued, EndedAt: enqueued.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate queue/flow delivery is idempotent.
	if err := repo.AppendFinalQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := repo.InsertFlow(ctx, cdr.FlowRecord{
		Domain: domain, CallStartedAt: started, Node: node, CallID: callID,
		ExecID: "ch-exec-1", RunID: "ch-run", Seq: 1, FlowID: "default", FlowVersion: 1,
		FlowNodeID: "menu", Title: "menu", Runnable: "menu", Result: "ok",
		StartedAt: enqueued, EndedAt: enqueued.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	detail, err = repo.GetCall(ctx, domain, node, callID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueueAttempts) != 1 || detail.QueueAttempts[0].ID != "ch-attempt-1" {
		t.Fatalf("cross-month queue attempts = %+v", detail.QueueAttempts)
	}
	if len(detail.Flows) != 1 || detail.Flows[0].RunID != "ch-run" {
		t.Fatalf("cross-month flows = %+v", detail.Flows)
	}

	calls, total, err := repo.ListCalls(ctx, CDRCallFilter{Domain: domain, Caller: "original", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(calls) != 1 || calls[0].CallID != callID {
		t.Fatalf("ListCalls = total %d, %+v", total, calls)
	}
	attempts, attemptTotal, err := repo.ListQueueAttempts(ctx, CDRQueueAttemptFilter{Domain: domain, QueueName: "support", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if attemptTotal != 1 || len(attempts) != 1 || attempts[0].ID != "ch-attempt-1" {
		t.Fatalf("ListQueueAttempts = total %d, %+v", attemptTotal, attempts)
	}
}
