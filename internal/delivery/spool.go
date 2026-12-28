// Package delivery holds the shared mechanics for asynchronous durable facts:
// typed spool wrapping, delivery counters and retry pacing. Each writer keeps
// its own coalescing and ordering rules; this package only centralizes the
// parts that must behave the same everywhere.
package delivery

import (
	"encoding/json"
	"log/slog"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/spool"
)

// Spool is a typed view of a per-kind disk spool. A nil *Spool or one opened
// with an empty directory behaves as a disabled no-op.
type Spool[T any] struct {
	kind   string
	disk   *spool.Disk
	logger *slog.Logger
}

// OpenSpool opens the spool directory for one record type. An empty dir
// disables persistence.
func OpenSpool[T any](dir, kind string, logger *slog.Logger) *Spool[T] {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Spool[T]{kind: kind, logger: logger}
	if dir != "" {
		s.disk = spool.NewKind(dir, kind, logger)
	}
	return s
}

// Enabled reports whether a backing disk spool was opened successfully.
func (s *Spool[T]) Enabled() bool {
	return s != nil && s.disk != nil
}

// Save persists record under key before it is accepted by the in-memory
// writer. A disabled spool is a no-op.
func (s *Spool[T]) Save(key string, record T) error {
	if s == nil || s.disk == nil {
		return nil
	}
	return s.disk.Put(key, record)
}

// Has reports whether a durable record exists for key.
func (s *Spool[T]) Has(key string) bool {
	return s != nil && s.disk != nil && s.disk.Has(key)
}

// Forget removes the durable copy after the consumer commit succeeds.
func (s *Spool[T]) Forget(key string) {
	if s == nil || s.disk == nil {
		return
	}
	s.disk.Remove(key)
}

// Replay decodes every durable record and invokes fn in Load order. Decode
// failures and callback errors are logged and skipped so one malformed record
// cannot block the rest of the recovery batch.
func (s *Spool[T]) Replay(fn func(T) error) {
	if s == nil || s.disk == nil || fn == nil {
		return
	}
	for _, file := range s.disk.LoadFiles() {
		var record T
		if err := json.Unmarshal(file.Data, &record); err != nil {
			metrics.Counter("spool_failures_total", map[string]string{
				"kind":      s.kind,
				"operation": "decode",
			}).Add(1)
			s.logger.Warn("decode spool record failed", "kind", s.kind, "file", file.Name, "error", err)
			s.disk.Quarantine(file.Name)
			continue
		}
		if err := fn(record); err != nil {
			s.logger.Warn("replay spool record failed", "kind", s.kind, "error", err)
		}
	}
}
