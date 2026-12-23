package reports

import (
	"context"
	"errors"
	"testing"
	"time"
)

type windowRollupStore struct {
	fakeRollupStore
	window  ReportWindow
	pending []time.Time
	called  [][2]time.Time
}

func (s *windowRollupStore) ReportWindow(context.Context, string, string, time.Time) (ReportWindow, error) {
	return s.window, nil
}

func (s *windowRollupStore) PendingBuckets(context.Context, string, string, time.Time, time.Time) ([]time.Time, error) {
	return s.pending, nil
}

func (s *windowRollupStore) ForEachCallRollup(_ context.Context, _ string, from, to time.Time, direction string, fn func(CallRollupRow) error) error {
	s.called = append(s.called, [2]time.Time{from, to})
	for _, row := range s.calls {
		if row.BucketStart.Before(from) || !row.BucketStart.Before(to) {
			continue
		}
		if direction != "" && row.Direction != direction {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func TestReportWindowClampsCurrentHourAndReturnsDataUntil(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	now := time.Date(2026, 12, 21, 5, 30, 0, 0, loc)
	dataUntil := time.Date(2026, 12, 21, 4, 0, 0, 0, loc)
	store := &windowRollupStore{
		window: ReportWindow{StartAt: time.Date(2026, 12, 21, 0, 0, 0, 0, loc), DataUntil: dataUntil, Initialized: true},
		calls: []CallRollupRow{
			{BucketStart: time.Date(2026, 12, 21, 1, 0, 0, 0, loc), Total: 2},
			{BucketStart: time.Date(2026, 12, 21, 3, 0, 0, 0, loc), Total: 3},
			{BucketStart: dataUntil, Total: 99},
		},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	report, err := svc.Calls(context.Background(), Query{
		Domain: "example.com",
		From:   time.Date(2026, 12, 21, 0, 15, 0, 0, loc),
		To:     now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.Total != 5 || report.To != dataUntil.Format(time.RFC3339) ||
		report.DataUntil != dataUntil.Format(time.RFC3339) || !report.Truncated {
		t.Fatalf("unexpected report window: summary=%+v from=%s to=%s data_until=%s truncated=%v",
			report.Summary, report.From, report.To, report.DataUntil, report.Truncated)
	}
	if len(store.called) != 1 || !store.called[0][0].Equal(time.Date(2026, 12, 21, 1, 0, 0, 0, loc)) ||
		!store.called[0][1].Equal(dataUntil) {
		t.Fatalf("rollup query range = %+v", store.called)
	}
}

func TestReportWindowReturnsRecomputingForDirtyHistory(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	now := time.Date(2026, 12, 21, 5, 30, 0, 0, loc)
	dirty := time.Date(2026, 12, 21, 2, 0, 0, 0, loc)
	store := &windowRollupStore{
		window:  ReportWindow{StartAt: time.Date(2026, 12, 21, 0, 0, 0, 0, loc), DataUntil: time.Date(2026, 12, 21, 5, 0, 0, 0, loc), Initialized: true},
		pending: []time.Time{dirty},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	_, err := svc.Calls(context.Background(), Query{
		Domain: "example.com",
		From:   time.Date(2026, 12, 21, 0, 0, 0, 0, loc),
		To:     now,
	})
	if !errors.Is(err, ErrReportRecomputing) {
		t.Fatalf("err = %v, want ErrReportRecomputing", err)
	}
	var rec *RecomputingError
	if !errors.As(err, &rec) || len(rec.Buckets) != 1 || !rec.Buckets[0].Equal(dirty) {
		t.Fatalf("recomputing error = %#v", err)
	}
}

func TestReportWindowInitializingReturnsRecomputing(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	now := time.Date(2026, 12, 21, 5, 30, 0, 0, loc)
	store := &windowRollupStore{
		window: ReportWindow{StartAt: time.Date(2026, 12, 21, 5, 0, 0, 0, loc), DataUntil: time.Date(2026, 12, 21, 5, 0, 0, 0, loc), Initialized: false},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	_, err := svc.Calls(context.Background(), Query{
		Domain: "example.com",
		From:   time.Date(2026, 12, 21, 0, 0, 0, 0, loc),
		To:     now,
	})
	if !errors.Is(err, ErrReportRecomputing) {
		t.Fatalf("err = %v, want ErrReportRecomputing", err)
	}
}

func TestReportWindowBackfillClampsStartAndTruncates(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	now := time.Date(2026, 12, 21, 5, 30, 0, 0, loc)
	startAt := time.Date(2026, 12, 21, 4, 0, 0, 0, loc)
	store := &windowRollupStore{
		window: ReportWindow{
			StartAt: startAt, DataUntil: time.Date(2026, 12, 21, 5, 0, 0, 0, loc),
			Initialized: true, Backfilling: true,
		},
		calls: []CallRollupRow{{BucketStart: startAt, Total: 1}},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	report, err := svc.Calls(context.Background(), Query{
		Domain: "example.com",
		From:   time.Date(2026, 12, 21, 0, 0, 0, 0, loc),
		To:     now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.From != startAt.Format(time.RFC3339) || report.Summary.Total != 1 || !report.Truncated {
		t.Fatalf("partial backfill report = from=%s total=%d truncated=%v", report.From, report.Summary.Total, report.Truncated)
	}
}

func TestReportWindowRejectsRequestEntirelyBeforeBackfill(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	now := time.Date(2026, 12, 21, 5, 30, 0, 0, loc)
	startAt := time.Date(2026, 12, 21, 4, 0, 0, 0, loc)
	store := &windowRollupStore{
		window: ReportWindow{
			StartAt: startAt, DataUntil: time.Date(2026, 12, 21, 5, 0, 0, 0, loc),
			Initialized: true, Backfilling: true,
		},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	_, err := svc.Calls(context.Background(), Query{
		Domain: "example.com",
		From:   time.Date(2026, 12, 21, 1, 0, 0, 0, loc),
		To:     time.Date(2026, 12, 21, 3, 0, 0, 0, loc),
	})
	if !errors.Is(err, ErrReportRecomputing) {
		t.Fatalf("err = %v, want ErrReportRecomputing", err)
	}
}

type versionedRollupStore struct {
	windowRollupStore
	snapshots [][]RollupBucketState
	index     int
}

func (s *versionedRollupStore) RollupBucketStates(context.Context, string, string, time.Time, time.Time) ([]RollupBucketState, error) {
	if s.index >= len(s.snapshots) {
		return s.snapshots[len(s.snapshots)-1], nil
	}
	result := s.snapshots[s.index]
	s.index++
	return result, nil
}

func TestReportReadDetectsConcurrentBucketChange(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	now := time.Date(2026, 12, 21, 5, 30, 0, 0, loc)
	from := time.Date(2026, 12, 21, 1, 0, 0, 0, loc)
	bucket := time.Date(2026, 12, 21, 1, 0, 0, 0, loc)
	store := &versionedRollupStore{
		windowRollupStore: windowRollupStore{
			window: ReportWindow{
				StartAt:     time.Date(2026, 12, 21, 0, 0, 0, 0, loc),
				DataUntil:   time.Date(2026, 12, 21, 5, 0, 0, 0, loc),
				Initialized: true,
			},
		},
		snapshots: [][]RollupBucketState{
			{{BucketStart: bucket, Status: "ready", Revision: 1, BuiltRevision: 1}},
			{{BucketStart: bucket, Status: "ready", Revision: 2, BuiltRevision: 2}},
		},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	_, err := svc.Calls(context.Background(), Query{Domain: "example.com", From: from, To: now})
	if !errors.Is(err, ErrReportRecomputing) {
		t.Fatalf("err = %v, want ErrReportRecomputing", err)
	}
}
