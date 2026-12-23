package retention

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeCDR struct {
	batches []int64
	calls   int
	err     error
}

func (f *fakeCDR) PurgeCDRBefore(context.Context, time.Time, int, string) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.calls++
	if len(f.batches) == 0 {
		return 0, nil
	}
	n := f.batches[0]
	f.batches = f.batches[1:]
	return n, nil
}

type fakeRecordingStore struct {
	candidates []RecordingCandidate
	purged     []uint64
	listErr    error
}

func (f *fakeRecordingStore) ListPurgeableRecordings(_ context.Context, _ time.Time, _ int) ([]RecordingCandidate, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := f.candidates
	f.candidates = nil
	return out, nil
}

func (f *fakeRecordingStore) MarkRecordingPurged(_ context.Context, id uint64, _ time.Time) error {
	f.purged = append(f.purged, id)
	return nil
}

type fakeHistory struct {
	deleted int64
	calls   int
	err     error
}

func (f *fakeHistory) DeleteClosedIntervalsBefore(context.Context, time.Time, int) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.calls++
	n := f.deleted
	f.deleted = 0
	return n, nil
}

func TestManagerRunOncePurgesCDRAndAgentHistory(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	cdrStore := &fakeCDR{batches: []int64{2, 1}}
	history := &fakeHistory{deleted: 3}
	manager := New(Options{
		Now:                   func() time.Time { return now },
		BatchSize:             2,
		CDRStore:              cdrStore,
		CDRRetention:          time.Hour,
		CDRInterval:           time.Minute,
		AgentHistoryStore:     history,
		AgentHistoryRetention: 24 * time.Hour,
		AgentHistoryInterval:  time.Minute,
	})
	rows, files, err := manager.RunOnce(context.Background(), TargetCDR)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 3 || files != 0 || cdrStore.calls != 2 {
		t.Fatalf("cdr rows=%d files=%d calls=%d", rows, files, cdrStore.calls)
	}
	rows, _, err = manager.RunOnce(context.Background(), TargetAgentHistory)
	if err != nil || rows != 3 {
		t.Fatalf("history rows=%d err=%v", rows, err)
	}
	statuses := manager.Status()
	if len(statuses) != 3 {
		t.Fatalf("statuses = %d", len(statuses))
	}
	byTarget := map[string]Status{}
	for _, status := range statuses {
		byTarget[status.Target] = status
	}
	if !byTarget[TargetCDR].Configured || byTarget[TargetCDR].TotalDeletedRows != 3 || byTarget[TargetCDR].LastSuccessAt == nil {
		t.Fatalf("unexpected cdr status: %+v", byTarget[TargetCDR])
	}
	if !byTarget[TargetAgentHistory].Configured || byTarget[TargetAgentHistory].TotalDeletedRows != 3 {
		t.Fatalf("unexpected history status: %+v", byTarget[TargetAgentHistory])
	}
	if byTarget[TargetRecordings].Configured {
		t.Fatalf("recordings should be disabled: %+v", byTarget[TargetRecordings])
	}
	if rows, _, err := manager.RunOnce(context.Background(), TargetRecordings); err != nil || rows != 0 {
		t.Fatalf("disabled target should no-op: rows=%d err=%v", rows, err)
	}
}

func TestManagerRecordingPurgeDeletesFilesAndMarksRows(t *testing.T) {
	root := t.TempDir()
	path1 := filepath.Join(root, "example.com", "fs1", "20261221", "call-1", "rec-1.wav")
	if err := os.MkdirAll(filepath.Dir(path1), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path1, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory at rec-2 path makes os.Remove fail so the row must
	// stay unpurged and be retried later.
	path2 := filepath.Join(root, "example.com", "fs1", "20261221", "call-2", "rec-2.wav")
	if err := os.MkdirAll(filepath.Join(path2, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := &fakeRecordingStore{candidates: []RecordingCandidate{
		{ID: 1, RecordingID: "rec-1", FilePath: "example.com/fs1/20261221/call-1/rec-1.wav"},
		{ID: 2, RecordingID: "rec-2", FilePath: "example.com/fs1/20261221/call-2/rec-2.wav"},
		{ID: 3, RecordingID: "rec-3", FilePath: ""},
	}}
	manager := New(Options{
		RecordingStore:     store,
		RecordingRoot:      root,
		RecordingRetention: time.Hour,
		RecordingInterval:  time.Minute,
	})
	rows, files, err := manager.RunOnce(context.Background(), TargetRecordings)
	if err == nil {
		t.Fatal("expected file deletion error for non-empty directory")
	}
	if rows != 2 || files != 1 {
		t.Fatalf("rows=%d files=%d", rows, files)
	}
	if _, statErr := os.Stat(path1); !os.IsNotExist(statErr) {
		t.Fatalf("recording file still exists: %v", statErr)
	}
	if len(store.purged) != 2 || store.purged[0] != 1 || store.purged[1] != 3 {
		t.Fatalf("purged = %v", store.purged)
	}
	statuses := manager.Status()
	for _, status := range statuses {
		if status.Target == TargetRecordings {
			if status.LastError == "" || status.TotalDeletedFiles != 1 || status.TotalDeletedRows != 2 {
				t.Fatalf("unexpected recording status: %+v", status)
			}
			return
		}
	}
	t.Fatal("recording status missing")
}

func TestManagerEscapesRejected(t *testing.T) {
	root := t.TempDir()
	store := &fakeRecordingStore{candidates: []RecordingCandidate{
		{ID: 1, RecordingID: "rec-1", FilePath: "../secret.wav"},
	}}
	manager := New(Options{
		RecordingStore:     store,
		RecordingRoot:      root,
		RecordingRetention: time.Hour,
		RecordingInterval:  time.Minute,
	})
	rows, files, err := manager.RunOnce(context.Background(), TargetRecordings)
	if err == nil || rows != 0 || files != 0 || len(store.purged) != 0 {
		t.Fatalf("traversal should fail: rows=%d files=%d err=%v purged=%v", rows, files, err, store.purged)
	}
}

func TestManagerCDRErrorStatus(t *testing.T) {
	manager := New(Options{
		CDRStore:     &fakeCDR{err: errors.New("db down")},
		CDRRetention: time.Hour,
		CDRInterval:  time.Minute,
	})
	if _, _, err := manager.RunOnce(context.Background(), TargetCDR); err == nil {
		t.Fatal("expected error")
	}
	for _, status := range manager.Status() {
		if status.Target == TargetCDR {
			if status.LastError != "db down" || status.LastSuccessAt != nil {
				t.Fatalf("unexpected status: %+v", status)
			}
			return
		}
	}
	t.Fatal("cdr status missing")
}

func TestResolvePathRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.wav")
	if err := os.WriteFile(secret, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.wav")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePath(root, "link.wav"); err == nil {
		t.Fatal("symlink escape must be rejected")
	}
	// Intermediate directory symlink escaping the root is rejected too.
	dirLink := filepath.Join(root, "dirlink")
	if err := os.Symlink(outside, dirLink); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePath(root, "dirlink/secret.wav"); err == nil {
		t.Fatal("directory symlink escape must be rejected")
	}
}
