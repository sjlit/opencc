package cdr_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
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
	st, err := store.Open(ctx, config.Database{
		Driver:          "mysql",
		DSN:             dsn,
		MaxOpenConns:    2,
		MaxIdleConns:    1,
		ConnMaxLifetime: config.Duration{Duration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	repo := st.CDR()
	node := "janitor-test-node"
	domain := "janitor-test.example.com"
	cleanup := func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, statement := range []string{
			"DELETE FROM cdr_legs WHERE node = ?",
			"DELETE FROM cdr_calls WHERE node = ?",
		} {
			_, _ = st.DB().ExecContext(cleanupCtx, statement, node)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	now := time.Now()
	for _, call := range []cdr.CallRecord{
		{Node: node, CallUUID: "stale-call", Domain: domain, Status: "in_progress", StartEpoch: now.Add(-3 * time.Hour).Unix()},
		{Node: node, CallUUID: "live-call", Domain: domain, Status: "in_progress", StartEpoch: now.Add(-3 * time.Hour).Unix()},
	} {
		if err := repo.UpsertCall(ctx, call, []cdr.LegRecord{{
			Node:       node,
			CallUUID:   call.CallUUID,
			LegUUID:    call.CallUUID + "-leg",
			Domain:     domain,
			Status:     "answered",
			StartEpoch: call.StartEpoch,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	janitor := cdr.NewJanitor(cdr.JanitorOptions{
		Repository: repo,
		Channels:   staticChannels{node: {"live-call"}},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		StaleAfter: 2 * time.Hour,
		Interval:   time.Minute,
	})
	result, err := janitor.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Marked != 1 || result.Live != 1 {
		t.Fatalf("unexpected janitor result: %+v", result)
	}

	stale, err := repo.GetCall(ctx, domain, node, "stale-call")
	if err != nil {
		t.Fatal(err)
	}
	if stale.Call.Status != "interrupted" || stale.Call.HangupCause != "stale_cleanup" {
		t.Fatalf("unexpected stale call: %+v", stale.Call)
	}
	if len(stale.Legs) != 1 || stale.Legs[0].Status != "ended" {
		t.Fatalf("unexpected stale legs: %+v", stale.Legs)
	}

	live, err := repo.GetCall(ctx, domain, node, "live-call")
	if err != nil {
		t.Fatal(err)
	}
	if live.Call.Status != "in_progress" {
		t.Fatalf("live call was modified: %+v", live.Call)
	}
}
