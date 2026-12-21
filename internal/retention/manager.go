package retention

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

const (
	TargetCDR          = "cdr"
	TargetRecordings   = "recordings"
	TargetAgentHistory = "agent_history"
)

// Status is the observable state of one retention target.
type Status struct {
	Target            string     `json:"target"`
	Configured        bool       `json:"configured"`
	RetentionSeconds  int64      `json:"retention_seconds"`
	IntervalSeconds   int64      `json:"interval_seconds"`
	LastRunAt         *time.Time `json:"last_run_at,omitempty"`
	LastSuccessAt     *time.Time `json:"last_success_at,omitempty"`
	LastError         string     `json:"last_error,omitempty"`
	LastDeletedRows   int64      `json:"last_deleted_rows"`
	LastDeletedFiles  int64      `json:"last_deleted_files"`
	TotalDeletedRows  int64      `json:"total_deleted_rows"`
	TotalDeletedFiles int64      `json:"total_deleted_files"`
}

// Options configures the retention manager.
type Options struct {
	Logger *slog.Logger
	Now    func() time.Time

	CDRStore     CDRStore
	CDRRetention time.Duration
	CDRInterval  time.Duration
	BatchSize    int

	RecordingStore     RecordingStore
	RecordingRoot      string
	RecordingRetention time.Duration
	RecordingInterval  time.Duration

	AgentHistoryStore     AgentHistoryStore
	AgentHistoryRetention time.Duration
	AgentHistoryInterval  time.Duration
}

type job struct {
	target    string
	retention time.Duration
	interval  time.Duration
	run       func(ctx context.Context, cutoff time.Time, batch int) (rows, files int64, err error)
}

type targetState struct {
	status Status
}

// Manager runs the configured retention jobs and exposes their status.
type Manager struct {
	logger *slog.Logger
	now    func() time.Time
	batch  int
	jobs   []job

	mu     sync.Mutex
	states map[string]*targetState
}

func New(opts Options) *Manager {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	batch := opts.BatchSize
	if batch <= 0 {
		batch = 1000
	}
	m := &Manager{
		logger: logger,
		now:    now,
		batch:  batch,
		states: make(map[string]*targetState),
	}
	addJob := func(target string, retention, interval time.Duration, run func(context.Context, time.Time, int) (int64, int64, error)) {
		state := &targetState{status: Status{
			Target:           target,
			Configured:       retention > 0 && interval > 0,
			RetentionSeconds: int64(retention / time.Second),
			IntervalSeconds:  int64(interval / time.Second),
		}}
		m.states[target] = state
		if state.status.Configured {
			m.jobs = append(m.jobs, job{target: target, retention: retention, interval: interval, run: run})
		}
	}

	addJob(TargetCDR, opts.CDRRetention, opts.CDRInterval, func(ctx context.Context, cutoff time.Time, batch int) (int64, int64, error) {
		if opts.CDRStore == nil {
			return 0, 0, nil
		}
		var rows int64
		cutoffEpoch := cutoff.Unix()
		for i := 0; i < 100; i++ {
			deleted, err := opts.CDRStore.PurgeCDRBefore(ctx, cutoffEpoch, batch, "")
			if err != nil {
				return rows, 0, err
			}
			rows += deleted
			if deleted < int64(batch) {
				break
			}
		}
		return rows, 0, nil
	})

	addJob(TargetRecordings, opts.RecordingRetention, opts.RecordingInterval, func(ctx context.Context, cutoff time.Time, batch int) (int64, int64, error) {
		if opts.RecordingStore == nil {
			return 0, 0, nil
		}
		var rows, files int64
		var failures int
		var lastErr error
		for i := 0; i < 100; i++ {
			candidates, err := opts.RecordingStore.ListPurgeableRecordings(ctx, cutoff, batch)
			if err != nil {
				return rows, files, err
			}
			if len(candidates) == 0 {
				break
			}
			failed := false
			for _, candidate := range candidates {
				if ctx.Err() != nil {
					return rows, files, ctx.Err()
				}
				if candidate.FilePath != "" {
					path, err := resolvePath(opts.RecordingRoot, candidate.FilePath)
					if err != nil {
						failures++
						lastErr = err
						failed = true
						continue
					}
					if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
						failures++
						lastErr = err
						failed = true
						continue
					}
					files++
				}
				if err := opts.RecordingStore.MarkRecordingPurged(ctx, candidate.ID, m.now()); err != nil {
					return rows, files, err
				}
				rows++
			}
			if failed || len(candidates) < batch {
				break
			}
		}
		if failures > 0 {
			if lastErr == nil {
				lastErr = os.ErrInvalid
			}
			return rows, files, lastErr
		}
		return rows, files, nil
	})

	addJob(TargetAgentHistory, opts.AgentHistoryRetention, opts.AgentHistoryInterval, func(ctx context.Context, cutoff time.Time, batch int) (int64, int64, error) {
		if opts.AgentHistoryStore == nil {
			return 0, 0, nil
		}
		var rows int64
		cutoffEpoch := cutoff.Unix()
		for i := 0; i < 100; i++ {
			deleted, err := opts.AgentHistoryStore.DeleteClosedIntervalsBefore(ctx, cutoffEpoch, batch)
			if err != nil {
				return rows, 0, err
			}
			rows += deleted
			if deleted < int64(batch) {
				break
			}
		}
		return rows, 0, nil
	})
	return m
}

func resolvePath(root, rel string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", os.ErrNotExist
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", os.ErrNotExist
		}
		return "", err
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == "." || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", os.ErrInvalid
	}
	full := filepath.Join(rootReal, clean)
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// A missing file (including a dangling symlink at the final
			// component) is removed by os.Remove as a no-op / symlink removal.
			return full, nil
		}
		return "", err
	}
	inside, err := filepath.Rel(rootReal, resolved)
	if err != nil || inside == "." || inside == ".." || filepath.IsAbs(inside) ||
		strings.HasPrefix(inside, ".."+string(os.PathSeparator)) {
		return "", os.ErrInvalid
	}
	return resolved, nil
}

// Run starts all configured jobs until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	if m == nil {
		return
	}
	var wg sync.WaitGroup
	for i := range m.jobs {
		j := m.jobs[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(j.interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					m.runJob(ctx, j)
				}
			}
		}()
	}
	<-ctx.Done()
	wg.Wait()
}

func (m *Manager) runJob(ctx context.Context, j job) {
	started := m.now()
	cutoff := started.Add(-j.retention)
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rows, files, err := j.run(runCtx, cutoff, m.batch)
	finished := m.now()
	m.mu.Lock()
	state := m.states[j.target]
	state.status.LastRunAt = &finished
	state.status.LastDeletedRows = rows
	state.status.LastDeletedFiles = files
	state.status.TotalDeletedRows += rows
	state.status.TotalDeletedFiles += files
	if err != nil {
		state.status.LastError = err.Error()
	} else {
		state.status.LastSuccessAt = &finished
		state.status.LastError = ""
	}
	m.mu.Unlock()
	if err != nil {
		m.logger.Warn("retention job failed", "target", j.target, "error", err, "deleted_rows", rows, "deleted_files", files)
		metrics.Counter("retention_purge_total", map[string]string{"target": j.target, "result": "error"}).Add(1)
		return
	}
	if rows > 0 || files > 0 {
		m.logger.Info("retention purged", "target", j.target, "rows", rows, "files", files)
	}
	metrics.Counter("retention_purge_total", map[string]string{"target": j.target, "result": "ok"}).Add(1)
	metrics.Counter("retention_purged_rows_total", map[string]string{"target": j.target}).Add(uint64(rows))
	metrics.Counter("retention_purged_files_total", map[string]string{"target": j.target}).Add(uint64(files))
	metrics.Gauge("retention_last_success_timestamp", map[string]string{"target": j.target}).Store(finished.Unix())
}

// RunOnce executes one target immediately. It is used by tests and operators.
func (m *Manager) RunOnce(ctx context.Context, target string) (rows, files int64, err error) {
	if m == nil {
		return 0, 0, nil
	}
	m.mu.Lock()
	state, ok := m.states[target]
	configured := ok && state.status.Configured
	m.mu.Unlock()
	if !ok {
		return 0, 0, os.ErrInvalid
	}
	if !configured {
		return 0, 0, nil
	}
	for _, j := range m.jobs {
		if j.target != target {
			continue
		}
		started := m.now()
		rows, files, err = j.run(ctx, started.Add(-j.retention), m.batch)
		finished := m.now()
		m.mu.Lock()
		state.status.LastRunAt = &finished
		state.status.LastDeletedRows = rows
		state.status.LastDeletedFiles = files
		state.status.TotalDeletedRows += rows
		state.status.TotalDeletedFiles += files
		if err != nil {
			state.status.LastError = err.Error()
			metrics.Counter("retention_purge_total", map[string]string{"target": target, "result": "error"}).Add(1)
		} else {
			state.status.LastSuccessAt = &finished
			state.status.LastError = ""
			metrics.Counter("retention_purge_total", map[string]string{"target": target, "result": "ok"}).Add(1)
			metrics.Counter("retention_purged_rows_total", map[string]string{"target": target}).Add(uint64(rows))
			metrics.Counter("retention_purged_files_total", map[string]string{"target": target}).Add(uint64(files))
			metrics.Gauge("retention_last_success_timestamp", map[string]string{"target": target}).Store(finished.Unix())
		}
		m.mu.Unlock()
		return rows, files, err
	}
	return 0, 0, nil
}

// Status returns a snapshot of all targets in deterministic order.
func (m *Manager) Status() []Status {
	if m == nil {
		return []Status{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.states))
	for name := range m.states {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]Status, 0, len(names))
	for _, name := range names {
		result = append(result, m.states[name].status)
	}
	return result
}
