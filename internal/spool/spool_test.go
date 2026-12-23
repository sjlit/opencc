package spool

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateDir(t *testing.T) {
	if err := ValidateDir(""); err != nil {
		t.Fatalf("empty dir should be allowed: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "nested", "spool")
	if err := ValidateDir(dir); err != nil {
		t.Fatalf("validate dir: %v", err)
	}
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDir(filepath.Join(file, "child")); err == nil {
		t.Fatal("expected error for path under a regular file")
	}
}

func TestDiskRoundTripAndRemove(t *testing.T) {
	dir := t.TempDir()
	d := NewKind(dir, "test", nil)
	if d == nil {
		t.Fatal("expected non-nil disk")
	}
	if err := d.Put("k1", map[string]string{"v": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Put("k2", map[string]string{"v": "2"}); err != nil {
		t.Fatal(err)
	}
	if got := len(d.Load()); got != 2 {
		t.Fatalf("loaded %d records, want 2", got)
	}
	d.Remove("k1")
	if got := len(d.Load()); got != 1 {
		t.Fatalf("loaded %d records after remove, want 1", got)
	}
	d.Remove("missing") // must be a no-op
}

func TestNewKindEmptyDirDisabled(t *testing.T) {
	if d := NewKind("  ", "test", nil); d != nil {
		t.Fatal("empty dir should disable spool")
	}
	var d *Disk
	if err := d.Put("k", "v"); err != nil {
		t.Fatalf("nil disk Put should be a no-op: %v", err)
	}
	d.Remove("k")
	if got := d.Load(); got != nil {
		t.Fatalf("nil disk Load = %v", got)
	}
}
