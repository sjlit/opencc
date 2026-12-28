package store

import (
	"context"
	"database/sql"
	"fmt"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/configstate"
	queuemodel "github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/store/model"
)

// LoadConfigSnapshot reads every desired configuration table in one
// repeatable-read transaction and returns an immutable snapshot.
func (s *Store) LoadConfigSnapshot(ctx context.Context) (*configstate.ConfigSnapshot, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store database is not configured")
	}
	var (
		domains       []string
		devices       []Device
		trunks        []Trunk
		inbound       []InboundRoute
		outbound      []OutboundRoute
		queues        []queuemodel.QueueDefinition
		calendars     []Calendar
		callerLists   []CallerList
		callerEntries []CallerEntryRecord
		releases      []FlowRelease
	)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if err = tx.WithContext(ctx).Model(&model.Domain{}).Order("name").Pluck("name", &domains).Error; err != nil {
			return fmt.Errorf("list domains: %w", err)
		}
		if devices, err = (&DeviceRepository{db: tx}).ListAllDevices(ctx); err != nil {
			return err
		}
		if trunks, err = (&TrunkRepository{db: tx}).ListAllTrunks(ctx); err != nil {
			return err
		}
		if inbound, err = (&InboundRouteRepository{db: tx}).ListAllInboundRoutes(ctx); err != nil {
			return err
		}
		if outbound, err = (&OutboundRouteRepository{db: tx}).ListAllOutboundRoutes(ctx); err != nil {
			return err
		}
		if queues, err = (&QueueRepository{db: tx}).ListAllQueues(ctx); err != nil {
			return err
		}
		if calendars, err = (&CalendarRepository{db: tx}).ListAllCalendars(ctx); err != nil {
			return err
		}
		if callerLists, err = (&CallerListRepository{db: tx}).ListAllCallerLists(ctx); err != nil {
			return err
		}
		if callerEntries, err = (&CallerListRepository{db: tx}).ListAllCallerEntryRecords(ctx); err != nil {
			return err
		}
		if releases, err = (&FlowRepository{db: tx}).ListFlowReleases(ctx); err != nil {
			return err
		}
		return nil
	}, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("load config snapshot: %w", err)
	}
	return configstate.BuildSnapshot(configstate.SnapshotInput{
		Domains:        domains,
		Devices:        devices,
		Trunks:         trunks,
		InboundRoutes:  inbound,
		OutboundRoutes: outbound,
		Queues:         queues,
		Calendars:      calendars,
		CallerLists:    callerLists,
		CallerEntries:  callerEntries,
		FlowReleases:   releases,
	}), nil
}
