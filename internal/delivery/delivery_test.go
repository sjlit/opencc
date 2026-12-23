package delivery

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

type testRecord struct {
	ID string `json:"id"`
}

func TestSpoolSaveReplayForget(t *testing.T) {
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sp := OpenSpool[testRecord](dir, "test_kind", logger)
	if !sp.Enabled() {
		t.Fatal("expected enabled spool")
	}
	if err := sp.Save("k1", testRecord{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := sp.Save("k2", testRecord{ID: "b"}); err != nil {
		t.Fatal(err)
	}
	// A malformed file must be quarantined without blocking valid records.
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got []string
	sp.Replay(func(r testRecord) error {
		got = append(got, r.ID)
		if r.ID == "a" {
			return errors.New("callback failed")
		}
		return nil
	})
	sort.Strings(got)
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("replayed = %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.json.corrupt")); err != nil {
		t.Fatalf("malformed file not quarantined: %v", err)
	}
	sp.Forget("k1")
	got = nil
	sp.Replay(func(r testRecord) error { got = append(got, r.ID); return nil })
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("records after forget = %v", got)
	}
}

func TestSpoolDisabledNoops(t *testing.T) {
	sp := OpenSpool[testRecord]("", "test_kind", nil)
	if sp.Enabled() {
		t.Fatal("empty dir should disable spool")
	}
	if err := sp.Save("k", testRecord{ID: "a"}); err != nil {
		t.Fatalf("disabled save: %v", err)
	}
	sp.Forget("k")
	sp.Replay(func(testRecord) error { t.Fatal("should not replay"); return nil })
	var nilSp *Spool[testRecord]
	if nilSp.Enabled() {
		t.Fatal("nil spool enabled")
	}
	if err := nilSp.Save("k", testRecord{}); err != nil {
		t.Fatalf("nil save: %v", err)
	}
}

func TestStatsCountersAndPending(t *testing.T) {
	stats := NewStats(MetricNames{
		Enqueued: "delivery_test_enqueued_total",
		Written:  "delivery_test_written_total",
		Dropped:  "delivery_test_dropped_total",
		Failed:   "delivery_test_failed_total",
		Pending:  "delivery_test_pending",
	})
	stats.AddEnqueued(2)
	stats.AddWritten(1)
	stats.AddDropped(1)
	stats.AddFailed(3)
	stats.SetPending(4)
	snap := stats.Snapshot()
	if snap.Enqueued != 2 || snap.Written != 1 || snap.Dropped != 1 || snap.Failed != 3 || snap.Pending != 4 {
		t.Fatalf("snapshot = %+v", snap)
	}
	var buf bytes.Buffer
	if err := metrics.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{
		"delivery_test_enqueued_total 2",
		"delivery_test_written_total 1",
		"delivery_test_dropped_total 1",
		"delivery_test_failed_total 3",
		"delivery_test_pending 4",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in metrics:\n%s", want, text)
		}
	}
}

func TestBackoff(t *testing.T) {
	b := NewBackoff(10*time.Millisecond, 25*time.Millisecond)
	t0 := time.Now()
	if !b.Allowed(false, t0) {
		t.Fatal("first attempt should be allowed")
	}
	b.Attempt(t0)
	if b.Allowed(false, t0.Add(5*time.Millisecond)) {
		t.Fatal("attempt within backoff should be blocked")
	}
	if !b.Allowed(true, t0.Add(time.Millisecond)) {
		t.Fatal("forced attempt should bypass backoff")
	}
	if got := b.Failure(); got != 20*time.Millisecond {
		t.Fatalf("after one failure = %v, want 20ms", got)
	}
	if got := b.Failure(); got != 25*time.Millisecond {
		t.Fatalf("capped backoff = %v, want 25ms", got)
	}
	b.Success()
	if got := b.Current(); got != 10*time.Millisecond {
		t.Fatalf("reset backoff = %v, want 10ms", got)
	}
	if !b.Allowed(false, t0.Add(10*time.Millisecond)) {
		t.Fatal("attempt after initial interval should be allowed")
	}
}
