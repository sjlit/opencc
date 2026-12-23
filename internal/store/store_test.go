package store

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/config"
)

func testDriver() string {
	driver := strings.ToLower(strings.TrimSpace(os.Getenv("OPENCC_TEST_DRIVER")))
	if driver == "" {
		return "mysql"
	}
	if driver == "postgresql" {
		return "postgres"
	}
	return driver
}

func testDSN() string {
	return os.Getenv("OPENCC_TEST_DSN")
}

func testDatabase(dsn string) config.Database {
	return config.Database{
		Driver:          testDriver(),
		DSN:             dsn,
		AutoMigrate:     true,
		MaxOpenConns:    2,
		MaxIdleConns:    1,
		ConnMaxLifetime: config.Duration{Duration: time.Minute},
	}
}

func openTestStore(t *testing.T, ctx context.Context) *Store {
	t.Helper()
	dsn := testDSN()
	if dsn == "" {
		t.Skip("OPENCC_TEST_DSN is not set")
	}
	st, err := OpenWithLogger(ctx, testDatabase(dsn), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err = st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = st.Domains().Ensure(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err = st.EnsureDefaultFlows(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err = st.DB().PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	return st
}

func ensureTestDomain(t *testing.T, st *Store, domain string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.Domains().Ensure(ctx, domain); err != nil {
		t.Fatalf("ensure test domain %s: %v", domain, err)
	}
}

var testUserSequence atomic.Uint64

func createTestUser(t *testing.T, st *Store, domain string) uint64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	username := fmt.Sprintf("test-user-%d-%d", time.Now().UnixNano(), testUserSequence.Add(1))
	user := User{
		Domain:       domain,
		Username:     username,
		PasswordHash: "x",
		Role:         UserRoleAgent,
		ACDEnabled:   true,
		Enabled:      true,
	}
	if err := st.Users().CreateUser(ctx, user); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	created, err := st.Users().GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatalf("load test user: %v", err)
	}
	return created.ID
}

// testExec runs raw cleanup SQL through GORM so the placeholder syntax is
// handled by the active dialect.
func testExec(tb testing.TB, st *Store, ctx context.Context, query string, args ...any) {
	tb.Helper()
	if err := st.GORM().WithContext(ctx).Exec(query, args...).Error; err != nil {
		tb.Logf("exec %q: %v", query, err)
	}
}

// TestMigrate runs against a disposable test database when OPENCC_TEST_DSN is
// set. It is intentionally skipped by default so unit tests do not mutate a
// shared development database.
func TestMigrate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	openTestStore(t, ctx)
}

func TestCDRUpsert(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()

	suffix := time.Now().UnixNano()
	callUUID := fmt.Sprintf("test-cdr-%d", suffix)
	legUUID := callUUID + "-leg"
	call := cdr.CallRecord{
		Node:         "fs-test",
		CallID:       callUUID,
		Domain:       "example.com",
		Direction:    "inbound",
		Caller:       "1000",
		Callee:       "2000",
		State:        "ringing",
		StartedEpoch: time.Now().Unix(),
		HangupCause:  "",
	}
	legs := []cdr.LegRecord{{
		Node:         "fs-test",
		CallID:       callUUID,
		LegID:        legUUID,
		Direction:    "inbound",
		State:        "ringing",
		StartedEpoch: call.StartedEpoch,
	}}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM cdr_legs WHERE node = ? AND call_id = ?", call.Node, call.CallID)
		testExec(t, st, cleanupCtx, "DELETE FROM cdr_calls WHERE node = ? AND call_id = ?", call.Node, call.CallID)
	})

	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}
	call.State = "ended"
	call.AnsweredEpoch = call.StartedEpoch + 5
	call.HangupEpoch = call.StartedEpoch + 30
	call.BillSeconds = 25
	legs[0].State = "ended"
	legs[0].AnsweredEpoch = call.AnsweredEpoch
	legs[0].HangupEpoch = call.HangupEpoch
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}

	var status string
	var billSeconds int
	var callCount int
	if err := st.GORM().WithContext(ctx).
		Raw("SELECT state, bill_seconds FROM cdr_calls WHERE node = ? AND call_id = ?", call.Node, call.CallID).
		Row().Scan(&status, &billSeconds); err != nil {
		t.Fatal(err)
	}
	if status != "ended" || billSeconds != 25 {
		t.Fatalf("unexpected call row status=%q bill=%d", status, billSeconds)
	}
	if err := st.GORM().WithContext(ctx).
		Raw("SELECT COUNT(*) FROM cdr_calls WHERE node = ? AND call_id = ?", call.Node, call.CallID).
		Row().Scan(&callCount); err != nil {
		t.Fatal(err)
	}
	if callCount != 1 {
		t.Fatalf("call rows = %d, want 1", callCount)
	}
	var legStatus string
	if err := st.GORM().WithContext(ctx).
		Raw("SELECT state FROM cdr_legs WHERE node = ? AND leg_id = ?", legs[0].Node, legs[0].LegID).
		Row().Scan(&legStatus); err != nil {
		t.Fatal(err)
	}
	if legStatus != "ended" {
		t.Fatalf("unexpected leg status %q", legStatus)
	}
}

func TestNormalizeDSN(t *testing.T) {
	normalized, err := normalizeDSN("opencc:pw@tcp(127.0.0.1:3306)/opencc?parseTime=true&loc=Local")
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := mysql.ParseDSN(normalized)
	if err != nil {
		t.Fatal(err)
	}
	if dsn.Loc != time.Local {
		t.Fatalf("loc = %v, want %v", dsn.Loc, time.Local)
	}
	_, offset := time.Now().In(time.Local).Zone()
	want := "'" + formatZoneOffset(offset) + "'"
	if dsn.Params["time_zone"] != want {
		t.Fatalf("time_zone = %q, want %q", dsn.Params["time_zone"], want)
	}
}

func TestSessionTimeZoneMatchesLocal(t *testing.T) {
	if testDriver() != "mysql" {
		t.Skip("MySQL-specific time zone check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)

	var zone string
	if err := st.GORM().WithContext(ctx).Raw("SELECT @@session.time_zone").Row().Scan(&zone); err != nil {
		t.Fatal(err)
	}
	_, offset := time.Now().In(time.Local).Zone()
	if want := formatZoneOffset(offset); zone != want {
		t.Fatalf("session time_zone = %q, want %q", zone, want)
	}

	var now time.Time
	if err := st.GORM().WithContext(ctx).Raw("SELECT NOW()").Row().Scan(&now); err != nil {
		t.Fatal(err)
	}
	if delta := time.Until(now); delta > 5*time.Second || delta < -5*time.Second {
		t.Fatalf("database NOW() differs from local time by %s", delta)
	}
}
