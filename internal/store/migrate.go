package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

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
	&model.CDRCall{},
	&model.CDRLeg{},
	&model.CDRQueueAttempt{},
	&model.CDRFlow{},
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
	if err := s.seedDefaultFlow(ctx); err != nil {
		return fmt.Errorf("seed default flow: %w", err)
	}
	return nil
}

// seedDefaultFlow makes the built-in smoke flow available in an empty
// database. The flow definition lives in ivr.DefaultFlow so the schema and the
// runtime fallback cannot drift apart.
func (s *Store) seedDefaultFlow(ctx context.Context) error {
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.Flow{}).
		Where("domain = ? AND flow_id = ?", "default", "default").
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	flow := ivr.DefaultFlow()
	flow.Domain = "default"
	definition, err := json.Marshal(flow)
	if err != nil {
		return err
	}
	row := model.Flow{
		Domain:     "default",
		FlowID:     flow.ID,
		Name:       flow.Name,
		Version:    flow.Version,
		Definition: string(definition),
		Enabled:    true,
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil
		}
		return err
	}
	return nil
}
