package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
)

// LeaseRunner runs fn while holding a cross-instance maintenance lease.
type LeaseRunner interface {
	WithMaintenanceLease(ctx context.Context, name string, fn func() error) error
}

// AnnotationOutbox reads and deletes projected disposition outbox rows.
type AnnotationOutbox interface {
	ListAnnotationOutbox(ctx context.Context, limit int) ([]cdrquery.AnnotationOutboxItem, error)
	DeleteAnnotationOutbox(ctx context.Context, item cdrquery.AnnotationOutboxItem) error
}

// AnnotationWriter writes a disposition into the CDR backend.
type AnnotationWriter interface {
	UpsertCallAnnotation(ctx context.Context, disposition cdrquery.CallDisposition) error
}

// AnnotationSync projects primary-database disposition changes into the
// active CDR archive.
type AnnotationSync struct {
	Outbox      AnnotationOutbox
	Annotations AnnotationWriter
	Lease       LeaseRunner
	Logger      *slog.Logger
}

func (s *AnnotationSync) Run(ctx context.Context) {
	if s == nil || s.Outbox == nil || s.Annotations == nil {
		return
	}
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		lease := s.Lease
		work := func() error {
			items, err := s.Outbox.ListAnnotationOutbox(runCtx, 200)
			if err != nil {
				return fmt.Errorf("list annotation outbox: %w", err)
			}
			for _, item := range items {
				if err := s.Annotations.UpsertCallAnnotation(runCtx, item.Disposition); err != nil {
					if errors.Is(err, cdrquery.ErrCDRNotFound) {
						if s.Logger != nil {
							s.Logger.Debug("cdr annotation waits for archived call",
								"call_id", item.Disposition.CallID, "node", item.Disposition.Node)
						}
					} else if s.Logger != nil {
						s.Logger.Warn("project cdr annotation failed",
							"call_id", item.Disposition.CallID, "node", item.Disposition.Node, "error", err)
					}
					continue
				}
				if err := s.Outbox.DeleteAnnotationOutbox(runCtx, item); err != nil && s.Logger != nil {
					s.Logger.Warn("delete cdr annotation outbox failed", "error", err)
				}
			}
			return nil
		}
		var err error
		if s.Lease != nil {
			err = lease.WithMaintenanceLease(runCtx, "cdr-annotation-sync", work)
		} else {
			err = work()
		}
		if err != nil && s.Logger != nil {
			s.Logger.Warn("cdr annotation sync failed", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

// ReportReconciler repairs report dirty markers for a finalized window.
type ReportReconciler interface {
	ReconcileClickHouseReportDirty(ctx context.Context, since, until time.Time) (int, error)
}

// ReportReconcile reconciles the ClickHouse -> primary report dirty boundary.
type ReportReconcile struct {
	Reconciler ReportReconciler
	Lease      LeaseRunner
	Logger     *slog.Logger
	Now        func() time.Time
}

func (r *ReportReconcile) Run(ctx context.Context) {
	if r == nil || r.Reconciler == nil {
		return
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	since := now().Add(-24 * time.Hour)
	run := func() {
		current := now()
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		work := func() error {
			_, err := r.Reconciler.ReconcileClickHouseReportDirty(runCtx, since, current)
			return err
		}
		var err error
		if r.Lease != nil {
			err = r.Lease.WithMaintenanceLease(runCtx, "cdr-report-reconcile", work)
		} else {
			err = work()
		}
		if err != nil {
			if r.Logger != nil {
				r.Logger.Warn("reconcile clickhouse report dirty markers failed", "error", err)
			}
			return
		}
		// Keep a small overlap so late-visible ClickHouse rows are revisited.
		since = current.Add(-5 * time.Minute)
	}
	run()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
