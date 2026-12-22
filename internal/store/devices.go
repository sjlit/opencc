package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrDeviceNotFound = errors.New("device not found")
	ErrDeviceExists   = errors.New("device already exists")
)

// Device is the persisted directory configuration for one device number.
// Runtime registration/ACD state lives in telephony.DeviceRegistry, not here.
type Device struct {
	Domain         string
	Number         string
	DisplayName    string
	Password       string
	CallTimeout    int
	UserContext    string
	CallerIDName   string
	CallerIDNumber string
	Enabled        bool
	Revision       uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type DeviceRepository struct {
	db *gorm.DB
}

func (s *Store) Devices() *DeviceRepository {
	return &DeviceRepository{db: s.db}
}

func (r *DeviceRepository) GetDevice(ctx context.Context, domain, number string) (*Device, error) {
	domain = normalizeFlowDomain(domain)
	number = strings.TrimSpace(number)
	if number == "" {
		return nil, ErrDeviceNotFound
	}
	var row model.Device
	err := r.db.WithContext(ctx).
		Where("domain = ? AND number = ?", domain, number).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeviceNotFound
		}
		return nil, fmt.Errorf("get device %s/%s: %w", domain, number, err)
	}
	device := deviceFromModel(row)
	return &device, nil
}

func (r *DeviceRepository) ListDevices(ctx context.Context, domain string) ([]Device, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Device
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("number").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list devices %s: %w", domain, err)
	}
	return devicesFromModels(rows), nil
}

type DeviceListFilter struct {
	Domain  string
	Query   string
	Enabled *bool
	Limit   int
	Offset  int
}

func (r *DeviceRepository) ListDevicesPage(ctx context.Context, filter DeviceListFilter) ([]Device, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.Device{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("number")+" OR "+likeClause("display_name")+" OR "+likeClause("caller_id_name")+" OR "+likeClause("caller_id_number")+")", pattern, pattern, pattern, pattern)
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count devices %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.Device
	if err := build().Order("number ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list devices %s: %w", domain, err)
	}
	return devicesFromModels(rows), total, nil
}

// CountDevices reports how many device rows exist for a domain, including
// disabled rows.
func (r *DeviceRepository) CountDevices(ctx context.Context, domain string) (int64, error) {
	domain = normalizeFlowDomain(domain)
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.Device{}).
		Where("domain = ?", domain).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count devices %s: %w", domain, err)
	}
	return count, nil
}

func (r *DeviceRepository) CreateDevice(ctx context.Context, device Device) error {
	device.Domain = normalizeFlowDomain(device.Domain)
	device.Number = strings.TrimSpace(device.Number)
	if err := r.ensureNoTrunkConflict(ctx, device.Domain, device.Number); err != nil {
		return err
	}
	row := newDeviceModel(device)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return ErrDeviceExists
		}
		return fmt.Errorf("create device %s/%s: %w", device.Domain, device.Number, err)
	}
	return nil
}

func (r *DeviceRepository) UpdateDevice(ctx context.Context, device Device) error {
	device.Domain = normalizeFlowDomain(device.Domain)
	device.Number = strings.TrimSpace(device.Number)
	if err := r.ensureNoTrunkConflict(ctx, device.Domain, device.Number); err != nil {
		return err
	}
	query := r.db.WithContext(ctx).Model(&model.Device{}).
		Where("domain = ? AND number = ?", device.Domain, device.Number)
	if device.Revision > 0 {
		query = query.Where("revision = ?", device.Revision)
	}
	result := query.Updates(map[string]any{
		"display_name":     device.DisplayName,
		"password":         device.Password,
		"call_timeout":     device.CallTimeout,
		"user_context":     device.UserContext,
		"caller_id_name":   device.CallerIDName,
		"caller_id_number": device.CallerIDNumber,
		"enabled":          device.Enabled,
		"revision":         gorm.Expr("revision + 1"),
	})
	if result.Error != nil {
		return fmt.Errorf("update device %s/%s: %w", device.Domain, device.Number, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var row model.Device
	if err := r.db.WithContext(ctx).Select("revision").
		Where("domain = ? AND number = ?", device.Domain, device.Number).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDeviceNotFound
		}
		return fmt.Errorf("check device %s/%s: %w", device.Domain, device.Number, err)
	}
	if device.Revision > 0 {
		return ErrRevisionConflict
	}
	return nil
}

// ensureNoTrunkConflict prevents a device number from colliding with a
// remote-register trunk username in the same directory domain.
func (r *DeviceRepository) ensureNoTrunkConflict(ctx context.Context, domain, number string) error {
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.Trunk{}).
		Where("domain = ? AND trunk_mode = ? AND register_user = ?", domain, string(TrunkModeRemoteRegister), number).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check trunk user conflict %s/%s: %w", domain, number, err)
	}
	if count > 0 {
		return ErrDirectoryUserExists
	}
	return nil
}

func (r *DeviceRepository) DeleteDevice(ctx context.Context, domain, number string) error {
	domain = normalizeFlowDomain(domain)
	number = strings.TrimSpace(number)
	result := r.db.WithContext(ctx).
		Where("domain = ? AND number = ?", domain, number).
		Delete(&model.Device{})
	if result.Error != nil {
		return fmt.Errorf("delete device %s/%s: %w", domain, number, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrDeviceNotFound
	}
	return nil
}

func (r *DeviceRepository) ListAllDevices(ctx context.Context) ([]Device, error) {
	var rows []model.Device
	if err := r.db.WithContext(ctx).Order("domain, number").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all devices: %w", err)
	}
	return devicesFromModels(rows), nil
}

func deviceFromModel(row model.Device) Device {
	return Device{
		Domain:         row.Domain,
		Number:         row.Number,
		DisplayName:    row.DisplayName,
		Password:       row.Password,
		CallTimeout:    row.CallTimeout,
		UserContext:    row.UserContext,
		CallerIDName:   row.CallerIDName,
		CallerIDNumber: row.CallerIDNumber,
		Enabled:        row.Enabled,
		Revision:       row.Revision,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

func devicesFromModels(rows []model.Device) []Device {
	result := make([]Device, 0, len(rows))
	for _, row := range rows {
		result = append(result, deviceFromModel(row))
	}
	return result
}

func newDeviceModel(device Device) model.Device {
	return model.Device{
		Domain:         device.Domain,
		Number:         device.Number,
		DisplayName:    device.DisplayName,
		Password:       device.Password,
		CallTimeout:    device.CallTimeout,
		UserContext:    device.UserContext,
		CallerIDName:   device.CallerIDName,
		CallerIDNumber: device.CallerIDNumber,
		Enabled:        device.Enabled,
		Revision:       1,
	}
}
