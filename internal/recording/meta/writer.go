package meta

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/recording"
	tprecording "github.com/sjlit/opencc/internal/telephony/recording"
)

const (
	recordingMetaQueueSize = 2048
	recordingMetaRetry     = 2 * time.Second
)

type recordingMetaEvent struct {
	started bool
	meta    tprecording.RecordingMeta
}

type pendingRecordingMeta struct {
	event   recordingMetaEvent
	nextAt  time.Time
	attempt int
}

// recordingMetaWriter persists recording lifecycle metadata asynchronously.
// Recording commands call Enqueue from their worker goroutine; database
// outages are retried without blocking call control.
// Store persists recording lifecycle metadata.
type Store interface {
	UpsertRecordingStarted(ctx context.Context, rec recording.Recording) error
	UpsertRecordingStopped(ctx context.Context, rec recording.Recording) error
}

type Writer struct {
	store  Store
	root   string
	logger *slog.Logger
	ch     chan recordingMetaEvent
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
}

func New(store Store, root string, logger *slog.Logger) *Writer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Writer{
		store:  store,
		root:   root,
		logger: logger,
		ch:     make(chan recordingMetaEvent, recordingMetaQueueSize),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
}

func (w *Writer) Enqueue(meta tprecording.RecordingMeta, started bool) {
	if w == nil {
		return
	}
	select {
	case w.ch <- recordingMetaEvent{started: started, meta: meta}:
	default:
		w.logger.Warn("recording metadata queue full; dropping event",
			"recording_id", meta.RecordingID, "started", started)
		metrics.Counter("recording_metadata_dropped_total", nil).Add(1)
	}
}

func (w *Writer) Run() {
	if w == nil {
		return
	}
	defer close(w.done)
	retry := time.NewTicker(recordingMetaRetry)
	defer retry.Stop()
	var pending []pendingRecordingMeta
	now := time.Now()
	attempt := func(ev recordingMetaEvent) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return w.write(ctx, ev)
	}
	retryDue := func() {
		if len(pending) == 0 {
			return
		}
		now = time.Now()
		kept := pending[:0]
		for _, item := range pending {
			if item.nextAt.After(now) {
				kept = append(kept, item)
				continue
			}
			item.attempt++
			if err := attempt(item.event); err != nil {
				item.nextAt = now.Add(recordingMetaRetry)
				if len(kept) < 5000 {
					kept = append(kept, item)
				} else {
					w.logger.Error("recording metadata retry backlog full; dropping event",
						"recording_id", item.event.meta.RecordingID, "error", err)
					metrics.Counter("recording_metadata_dropped_total", nil).Add(1)
				}
				continue
			}
		}
		pending = kept
	}
	for {
		select {
		case ev := <-w.ch:
			if err := attempt(ev); err != nil {
				metrics.Counter("recording_metadata_write_failures_total", nil).Add(1)
				w.logger.Warn("recording metadata write failed; retrying",
					"recording_id", ev.meta.RecordingID, "started", ev.started, "error", err)
				pending = append(pending, pendingRecordingMeta{event: ev, nextAt: time.Now().Add(recordingMetaRetry)})
			}
		case <-retry.C:
			retryDue()
		case <-w.stop:
			// Drain queued callbacks once with a short budget.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case ev := <-w.ch:
					if err := attempt(ev); err != nil {
						pending = append(pending, pendingRecordingMeta{event: ev, nextAt: time.Now().Add(recordingMetaRetry)})
					}
				default:
					retryDue()
					return
				}
			}
			w.logger.Warn("recording metadata drain budget exhausted", "pending", len(pending))
			return
		}
	}
}

func (w *Writer) Close(ctx context.Context) {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.stop) })
	select {
	case <-w.done:
	case <-ctx.Done():
	}
}

func (w *Writer) write(ctx context.Context, ev recordingMetaEvent) error {
	if w == nil || w.store == nil {
		return nil
	}
	meta := ev.meta
	if ev.started {
		return w.store.UpsertRecordingStarted(ctx, recording.Recording{
			RecordingID:  meta.RecordingID,
			Domain:       meta.Domain,
			Node:         meta.Node,
			CallID:       meta.CallID,
			LegID:        meta.AgentLegID,
			UserID:       meta.UserID,
			DeviceNumber: meta.DeviceNumber,
			FilePath:     meta.RelPath,
			StartedAt:    meta.StartedAt,
		})
	}
	status := recording.StatusCompleted
	size := int64(0)
	errText := ""
	if meta.Err != nil {
		status = recording.StatusFailed
		errText = truncateRecordingError(meta.Err.Error())
	} else {
		path, err := safeRecordingPath(w.root, meta.RelPath)
		if err == nil {
			info, statErr := os.Stat(path)
			switch {
			case statErr == nil:
				size = info.Size()
			case errors.Is(statErr, os.ErrNotExist):
				status = recording.StatusMissing
				errText = "recording file missing after stop"
			default:
				status = recording.StatusFailed
				errText = truncateRecordingError(statErr.Error())
			}
		} else {
			status = recording.StatusFailed
			errText = truncateRecordingError(err.Error())
		}
	}
	stoppedAt := meta.StoppedAt
	if stoppedAt.IsZero() {
		stoppedAt = time.Now()
	}
	startedAt := meta.StartedAt
	if startedAt.IsZero() {
		startedAt = stoppedAt
	}
	return w.store.UpsertRecordingStopped(ctx, recording.Recording{
		RecordingID:  meta.RecordingID,
		Domain:       meta.Domain,
		Node:         meta.Node,
		CallID:       meta.CallID,
		LegID:        meta.AgentLegID,
		UserID:       meta.UserID,
		DeviceNumber: meta.DeviceNumber,
		FilePath:     meta.RelPath,
		Status:       status,
		StartedAt:    startedAt,
		StoppedAt:    &stoppedAt,
		SizeBytes:    size,
		Error:        errText,
	})
}

func truncateRecordingError(value string) string {
	if len(value) <= 500 {
		return value
	}
	return value[:500]
}

func safeRecordingPath(root, rel string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", os.ErrNotExist
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == "." || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", os.ErrInvalid
	}
	return filepath.Join(root, clean), nil
}
