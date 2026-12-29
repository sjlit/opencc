package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/store/model"
)

// autoMigrateModels is the authoritative schema during development. Order is
// dependency-friendly: domains are created before every table that references
// them. Foreign keys are declared explicitly on the models.

var autoMigrateModels = []any{
	&model.Domain{},
	&model.Device{},
	&model.Role{},
	&model.RolePermission{},
	&model.Department{},
	&model.User{},
	&model.AuthSession{},
	&model.AuditLog{},
	&model.Trunk{},
	&model.Queue{},
	&model.QueueMember{},
	&model.DispositionCode{},
	&model.Calendar{},
	&model.CallerList{},
	&model.CallerEntry{},
	&model.CallDisposition{},
	&model.CDRCallCheckpoint{},
	&model.CDRQueueAttemptCheckpoint{},
	&model.CDRAnnotationOutbox{},
	&model.Flow{},
	&model.FlowRelease{},
	&model.InboundRoute{},
	&model.OutboundRoute{},
	&model.FlowRun{},
	&model.Recording{},
	&model.AgentStateInterval{},
	&model.ReportCallRollup{},
	&model.ReportQueueRollup{},
	&model.ReportAgentStateRollup{},
	&model.ReportAgentActivityRollup{},
	&model.ReportBucket{},
	&model.ReportWatermark{},
}

// Migrate creates or updates the schema from the models. It is a no-op when
// database.auto_migrate is false.
func (s *Store) Migrate(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store is not open")
	}
	if s.autoMigrate {
		driver := strings.ToLower(strings.TrimSpace(s.db.Dialector.Name()))
		if driver == "postgres" || driver == "postgresql" {
			// PostgreSQL adds foreign keys inline during CREATE TABLE while
			// composite unique indexes are created afterwards. Create tables
			// and indexes first, then run a second pass that adds constraints.
			base := s.db.Session(&gorm.Session{})
			base.Config.IgnoreRelationshipsWhenMigrating = true
			if err := base.WithContext(ctx).AutoMigrate(autoMigrateModels...); err != nil {
				return fmt.Errorf("auto migrate: %w", err)
			}
		}
		if err := s.db.WithContext(ctx).AutoMigrate(autoMigrateModels...); err != nil {
			return fmt.Errorf("auto migrate: %w", err)
		}
	}
	if err := migrateControlCDRSchema(ctx, s.db, s.db.Dialector.Name()); err != nil {
		return fmt.Errorf("migrate control cdr schema: %w", err)
	}
	return nil
}

// EnsureDefaultFlows makes sure every configured domain owns the built-in
// smoke flow and its own active release.
func (s *Store) EnsureDefaultFlows(ctx context.Context, domains ...string) error {
	for _, raw := range domains {
		name, err := tenantdomain.Validate(raw)
		if err != nil {
			return err
		}
		if err := s.seedDefaultFlowForDomain(ctx, name); err != nil {
			return fmt.Errorf("seed default flow %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) seedDefaultFlowForDomain(ctx context.Context, domain string) error {
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.Flow{}).
		Where("domain = ? AND flow_id = ?", domain, "default").
		Count(&count).Error; err != nil {
		return err
	}
	flow := flow.DefaultFlow()
	flow.Domain = domain
	definition, err := json.Marshal(flow)
	if err != nil {
		return err
	}
	now := time.Now()
	if count > 0 {
		return s.ensureDefaultRelease(ctx, domain, flow.ID, flow.Version, now)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.Flow{
			Domain:     domain,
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
			Domain:        domain,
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

func (s *Store) ensureDefaultRelease(ctx context.Context, domain, flowID string, version int, now time.Time) error {
	var existing model.FlowRelease
	err := s.db.WithContext(ctx).
		Where("domain = ? AND flow_id = ?", domain, flowID).
		First(&existing).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	release := model.FlowRelease{
		Domain:        domain,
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
