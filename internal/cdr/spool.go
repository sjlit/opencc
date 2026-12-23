package cdr

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// diskSpool stores final facts as one small JSON file per record key. A file
// is created before the record is accepted by the in-memory writer and removed
// only after the database commit succeeds, so a database outage or process
// crash can be replayed idempotently on the next start.
type diskSpool struct {
	dir    string
	logger *slog.Logger
}

func newDiskSpool(dir string, logger *slog.Logger) *diskSpool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logger.Error("create cdr spool directory failed", "dir", dir, "error", err)
		return nil
	}
	return &diskSpool{dir: dir, logger: logger}
}

func (s *diskSpool) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:])+".json")
}

func (s *diskSpool) put(key string, value any) error {
	if s == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".spool-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, s.path(key)); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (s *diskSpool) remove(key string) {
	if s == nil {
		return
	}
	if err := os.Remove(s.path(key)); err != nil && !os.IsNotExist(err) && s.logger != nil {
		s.logger.Warn("remove cdr spool file failed", "key", key, "error", err)
	}
}

func (s *diskSpool) load() [][]byte {
	if s == nil {
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("read cdr spool directory failed", "dir", s.dir, "error", err)
		}
		return nil
	}
	result := make([][]byte, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("read cdr spool file failed", "file", entry.Name(), "error", err)
			}
			continue
		}
		result = append(result, data)
	}
	return result
}
