package store

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr/contracttest"
	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
)

func cleanupContractPrimary(t *testing.T, gdb *gorm.DB, domain string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, table := range []string{
		"cdr_legs", "cdr_calls", "cdr_queue_attempts", "flow_run_steps",
		"call_dispositions", "cdr_annotation_outbox",
		"report_buckets", "report_watermarks",
		"report_call_rollups", "report_queue_rollups",
		"report_agent_state_rollups", "report_agent_activity_rollups",
	} {
		_ = gdb.WithContext(ctx).Exec("DELETE FROM "+table+" WHERE domain = ?", domain).Error
	}
	_ = gdb.WithContext(ctx).Exec("DELETE FROM domains WHERE name = ?", domain).Error
}

func TestCDRBackendContractSQL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	st := openTestStore(t, ctx)
	contracttest.Run(t, st.CDR(), contracttest.Options{
		Cleanup: func(t *testing.T, domain string, _ []string) {
			t.Helper()
			cleanupContractPrimary(t, st.GORM(), domain)
		},
		SetDisposition: func(ctx context.Context, disposition cdrquery.CallDisposition) error {
			if err := st.Domains().Ensure(ctx, disposition.Domain); err != nil {
				return err
			}
			if _, err := st.Dispositions().UpsertCallDisposition(ctx, disposition); err != nil {
				return err
			}
			return st.CDR().UpsertCallAnnotation(ctx, disposition)
		},
	})
}

func TestCDRBackendContractClickHouse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	st, chDB := openClickHouseTestStore(t, ctx)
	contracttest.Run(t, st.CDR(), contracttest.Options{
		Cleanup: func(t *testing.T, domain string, nodes []string) {
			t.Helper()
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cleanupCancel()
			for _, table := range []string{"cdr_calls", "cdr_legs", "cdr_queue_attempts", "flow_run_steps", "cdr_call_annotations"} {
				_ = chDB.WithContext(cleanupCtx).Exec("ALTER TABLE "+table+" DELETE WHERE domain = ?", domain).Error
				for _, node := range nodes {
					_ = chDB.WithContext(cleanupCtx).Exec("ALTER TABLE "+table+" DELETE WHERE node = ?", node).Error
				}
			}
			cleanupContractPrimary(t, st.GORM(), domain)
		},
		SetDisposition: func(ctx context.Context, disposition cdrquery.CallDisposition) error {
			if err := st.Domains().Ensure(ctx, disposition.Domain); err != nil {
				return err
			}
			if _, err := st.Dispositions().UpsertCallDisposition(ctx, disposition); err != nil {
				return err
			}
			if err := st.CDR().UpsertCallAnnotation(ctx, disposition); err != nil {
				return err
			}
			items, err := st.ListAnnotationOutbox(ctx, 200)
			if err != nil {
				return err
			}
			for _, item := range items {
				if item.Disposition.Domain == disposition.Domain &&
					item.Disposition.Node == disposition.Node &&
					item.Disposition.CallID == disposition.CallID {
					if err := st.DeleteAnnotationOutbox(ctx, item); err != nil {
						return err
					}
				}
			}
			return nil
		},
	})
}
