package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store/model"
)

// autoMigrateModels is the authoritative schema during development. Order is
// kept dependency-friendly even though foreign key creation is disabled.
var autoMigrateModels = []any{
	&model.Device{},
	&model.User{},
	&model.AuthSession{},
	&model.AuditLog{},
	&model.InboundRoute{},
	&model.OutboundRoute{},
	&model.Trunk{},
	&model.Queue{},
	&model.QueueMember{},
	&model.Flow{},
	&model.FlowRelease{},
	&model.FlowRun{},
	&model.FlowRunStep{},
	&model.CDRCall{},
	&model.CDRLeg{},
	&model.CDRQueueAttempt{},
	&model.CDRFlow{},
	&model.Recording{},
	&model.AgentStateInterval{},
}

// Migrate creates or updates the schema from the models. It is a no-op when
// database.auto_migrate is false.
func (s *Store) Migrate(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store is not open")
	}
	if !s.autoMigrate {
		return nil
	}
	if err := s.db.WithContext(ctx).AutoMigrate(autoMigrateModels...); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}
	if err := s.backfillLegacyFlowReleases(ctx); err != nil {
		return fmt.Errorf("backfill legacy flow releases: %w", err)
	}
	if err := s.dropLegacyFlowEnabledColumn(ctx); err != nil {
		return fmt.Errorf("drop legacy flow enabled column: %w", err)
	}
	if err := s.seedDefaultFlow(ctx); err != nil {
		return fmt.Errorf("seed default flow: %w", err)
	}
	return nil
}

// seedDefaultFlow makes the built-in smoke flow available in an empty
// database. The flow definition lives in ivr.DefaultFlow so the schema and the
// runtime fallback cannot drift apart.
// backfillLegacyFlowReleases preserves the old enabled-version selection when
// migrating a database that still has flows.enabled. Fresh databases and
// already migrated ones have no enabled column and are left untouched.
func (s *Store) backfillLegacyFlowReleases(ctx context.Context) error {
	hasEnabled, err := s.flowTableHasColumn("enabled")
	if err != nil || !hasEnabled {
		return err
	}
	var rows []struct {
		Domain  string
		FlowID  string
		Version int
	}
	if err := s.db.WithContext(ctx).
		Raw("SELECT domain, flow_id, MAX(version) AS version FROM flows WHERE enabled = ? GROUP BY domain, flow_id", true).
		Scan(&rows).Error; err != nil {
		return err
	}
	now := time.Now()
	for _, row := range rows {
		release := model.FlowRelease{
			Domain:        row.Domain,
			FlowID:        row.FlowID,
			ActiveVersion: row.Version,
			Revision:      1,
			UpdatedAt:     now,
		}
		if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "domain"}, {Name: "flow_id"}},
			DoNothing: true,
		}).Create(&release).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) flowTableHasColumn(name string) (bool, error) {
	if !s.db.Migrator().HasTable("flows") {
		return false, nil
	}
	columns, err := s.db.Migrator().ColumnTypes(&model.Flow{})
	if err != nil {
		return false, err
	}
	for _, column := range columns {
		if strings.EqualFold(column.Name(), name) {
			return true, nil
		}
	}
	return false, nil
}

// dropLegacyFlowEnabledColumn removes the old flows.enabled flag. Active
// publication now lives in flow_releases; development databases are allowed to
// be rewritten directly.
func (s *Store) dropLegacyFlowEnabledColumn(ctx context.Context) error {
	hasEnabled, err := s.flowTableHasColumn("enabled")
	if err != nil || !hasEnabled {
		return err
	}
	return s.db.WithContext(ctx).Exec("ALTER TABLE flows DROP COLUMN enabled").Error
}

func (s *Store) seedDefaultFlow(ctx context.Context) error {
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.Flow{}).
		Where("domain = ? AND flow_id = ?", "default", "default").
		Count(&count).Error; err != nil {
		return err
	}
	flow := ivr.DefaultFlow()
	flow.Domain = "default"
	definition, err := json.Marshal(flow)
	if err != nil {
		return err
	}
	now := time.Now()
	if count > 0 {
		// Existing development database seeded before flow_releases existed:
		// make sure the built-in default flow has an active release pointer.
		return s.ensureDefaultRelease(ctx, flow.ID, flow.Version, now)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.Flow{
			Domain:     "default",
			FlowID:     flow.ID,
			Name:       flow.Name,
			Version:    flow.Version,
			Definition: string(definition),
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateKey(err) {
				return nil
			}
			return err
		}
		release := model.FlowRelease{
			Domain:        "default",
			FlowID:        flow.ID,
			ActiveVersion: flow.Version,
			Revision:      1,
			UpdatedAt:     now,
		}
		if err := tx.Create(&release).Error; err != nil && !isDuplicateKey(err) {
			return err
		}
		return nil
	})
}

func (s *Store) ensureDefaultRelease(ctx context.Context, flowID string, version int, now time.Time) error {
	var existing model.FlowRelease
	err := s.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ?", "default", flowID).
		First(&existing).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	release := model.FlowRelease{
		Domain:        "default",
		FlowID:        flowID,
		ActiveVersion: version,
		Revision:      1,
		UpdatedAt:     now,
	}
	if err := s.db.WithContext(ctx).Create(&release).Error; err != nil && !isDuplicateKey(err) {
		return err
	}
	return nil
}
