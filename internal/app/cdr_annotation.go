package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/store"
)

// annotationSyncLoop projects primary-database disposition changes into the
// active CDR archive. SQL deployments have no outbox rows because they join
// call_dispositions directly.
func (a *App) annotationSyncLoop(ctx context.Context) {
	if a.store == nil || a.store.CDRBackendKind() != "clickhouse" {
		return
	}
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		err := a.store.WithMaintenanceLease(runCtx, "cdr-annotation-sync", func() error {
			items, err := a.store.ListAnnotationOutbox(runCtx, 200)
			if err != nil {
				return fmt.Errorf("list annotation outbox: %w", err)
			}
			for _, item := range items {
				if err := a.store.CDR().UpsertCallAnnotation(runCtx, item.Disposition); err != nil {
					if errors.Is(err, store.ErrCDRNotFound) {
						a.logger.Debug("cdr annotation waits for archived call",
							"call_id", item.Disposition.CallID, "node", item.Disposition.Node)
					} else {
						a.logger.Warn("project cdr annotation failed",
							"call_id", item.Disposition.CallID, "node", item.Disposition.Node, "error", err)
					}
					continue
				}
				if err := a.store.DeleteAnnotationOutbox(runCtx, item); err != nil {
					a.logger.Warn("delete cdr annotation outbox failed", "error", err)
				}
			}
			return nil
		})
		if err != nil {
			a.logger.Warn("cdr annotation sync failed", "error", err)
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

var _ = slog.Default
