// Package spool stores final facts as one small JSON file per record key. A
// file is created before the record is accepted by an in-memory writer and
// removed only after the database commit succeeds, so a database outage or
// process crash can be replayed idempotently on the next start.
package spool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/sjlit/opencc/internal/metrics"
)

type Disk struct {
	dir    string
	kind   string
	logger *slog.Logger
}

// ValidateDir checks that a configured spool directory exists and is writable.
// An empty directory means the spool is deliberately disabled and returns nil.
// Callers use this at startup so a broken spool path fails fast instead of
// silently disabling durability.
func ValidateDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create spool directory %s: %w", dir, err)
	}
	probe, err := os.CreateTemp(dir, ".spool-probe-*")
	if err != nil {
		return fmt.Errorf("spool directory %s is not writable: %w", dir, err)
	}
	name := probe.Name()
	if _, err := probe.WriteString("ok"); err != nil {
		_ = probe.Close()
		_ = os.Remove(name)
		return fmt.Errorf("spool directory %s is not writable: %w", dir, err)
	}
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("spool directory %s is not writable: %w", dir, err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("spool directory %s cannot remove probe file: %w", dir, err)
	}
	return nil
}

// New creates a disk spool without a metric kind. Prefer NewKind in
// production so failures are attributed by fact kind.
func New(dir string, logger *slog.Logger) *Disk {
	return NewKind(dir, "", logger)
}

// NewKind creates a disk spool for one kind of durable fact. It returns nil
// when dir is empty (spooling disabled) or initialization fails; callers in
// production validate configured directories at startup with ValidateDir.
func NewKind(dir, kind string, logger *slog.Logger) *Disk {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logger.Error("create spool directory failed", "kind", kind, "dir", dir, "error", err)
		recordFailure(kind, "init")
		return nil
	}
	return &Disk{dir: dir, kind: kind, logger: logger}
}

func recordFailure(kind, operation string) {
	metrics.Counter("spool_failures_total", map[string]string{
		"kind":      kind,
		"operation": operation,
	}).Add(1)
}

func (s *Disk) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:])+".json")
}

func (s *Disk) Put(key string, value any) error {
	if s == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		recordFailure(s.kind, "encode")
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".spool-*.tmp")
	if err != nil {
		recordFailure(s.kind, "write")
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		recordFailure(s.kind, "write")
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		recordFailure(s.kind, "write")
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		recordFailure(s.kind, "write")
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, s.path(key)); err != nil {
		recordFailure(s.kind, "write")
		_ = os.Remove(tmpName)
		return err
	}
	syncDir(s.dir)
	return nil
}

// syncDir makes the rename durable. Failures are best-effort: the file is
// already visible and the caller has already received success.
func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}

// Has reports whether a durable record for key currently exists.
func (s *Disk) Has(key string) bool {
	if s == nil {
		return false
	}
	_, err := os.Stat(s.path(key))
	return err == nil
}

func (s *Disk) Remove(key string) {
	if s == nil {
		return
	}
	if err := os.Remove(s.path(key)); err != nil && !os.IsNotExist(err) {
		recordFailure(s.kind, "remove")
		if s.logger != nil {
			s.logger.Warn("remove spool file failed", "kind", s.kind, "key", key, "error", err)
		}
	}
}

// File is one spooled record together with its on-disk name so callers can
// quarantine records they cannot decode.
type File struct {
	Name string
	Data []byte
}

func (s *Disk) LoadFiles() []File {
	if s == nil {
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		recordFailure(s.kind, "load")
		if s.logger != nil {
			s.logger.Warn("read spool directory failed", "kind", s.kind, "dir", s.dir, "error", err)
		}
		return nil
	}
	result := make([]File, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			recordFailure(s.kind, "load")
			if s.logger != nil {
				s.logger.Warn("read spool file failed", "kind", s.kind, "file", entry.Name(), "error", err)
			}
			continue
		}
		result = append(result, File{Name: entry.Name(), Data: data})
	}
	return result
}

func (s *Disk) Load() [][]byte {
	files := s.LoadFiles()
	if len(files) == 0 {
		return nil
	}
	result := make([][]byte, 0, len(files))
	for _, file := range files {
		result = append(result, file.Data)
	}
	return result
}

// Quarantine renames an undecodable spool file so it is not retried forever.
// The original bytes are kept with a .corrupt suffix for manual inspection.
func (s *Disk) Quarantine(name string) {
	if s == nil || name == "" || filepath.Base(name) != name {
		return
	}
	src := filepath.Join(s.dir, name)
	dst := filepath.Join(s.dir, name+".corrupt")
	if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
		recordFailure(s.kind, "quarantine")
		if s.logger != nil {
			s.logger.Warn("quarantine spool file failed", "kind", s.kind, "file", name, "error", err)
		}
	}
}
