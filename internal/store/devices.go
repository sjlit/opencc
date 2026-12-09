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

// Device is the persisted directory configuration for one extension. Runtime
// registration/agent state lives in telephony.DeviceRegistry, not here.
type Device struct {
	Domain         string
	Extension      string
	DisplayName    string
	Password       string
	CallTimeout    int
	Contact        string
	UserContext    string
	CallerIDName   string
	CallerIDNumber string
	Enabled        bool
	Version        uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type DeviceRepository struct {
	db *gorm.DB
}

func (s *Store) Devices() *DeviceRepository {
	return &DeviceRepository{db: s.db}
}

func (r *DeviceRepository) GetDevice(ctx context.Context, domain, extension string) (*Device, error) {
	domain = normalizeFlowDomain(domain)
	extension = strings.TrimSpace(extension)
	if extension == "" {
		return nil, ErrDeviceNotFound
	}
	var row model.Device
	err := r.db.WithContext(ctx).
		Where("domain = ? AND extension = ?", domain, extension).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeviceNotFound
		}
		return nil, fmt.Errorf("get device %s/%s: %w", domain, extension, err)
	}
	device := deviceFromModel(row)
	return &device, nil
}

func (r *DeviceRepository) ListDevices(ctx context.Context, domain string) ([]Device, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Device
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("extension").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list devices %s: %w", domain, err)
	}
	return devicesFromModels(rows), nil
}

// CountDevices reports how many device rows exist for a domain, including
// disabled rows. It lets the directory provider distinguish "domain not
// migrated yet" from "user disabled/removed".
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
	device.Extension = strings.TrimSpace(device.Extension)
	if err := r.ensureNoTrunkConflict(ctx, device.Domain, device.Extension); err != nil {
		return err
	}
	row := newDeviceModel(device)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return ErrDeviceExists
		}
		return fmt.Errorf("create device %s/%s: %w", device.Domain, device.Extension, err)
	}
	return nil
}

func (r *DeviceRepository) UpdateDevice(ctx context.Context, device Device) error {
	device.Domain = normalizeFlowDomain(device.Domain)
	device.Extension = strings.TrimSpace(device.Extension)
	if err := r.ensureNoTrunkConflict(ctx, device.Domain, device.Extension); err != nil {
		return err
	}
	query := r.db.WithContext(ctx).Model(&model.Device{}).
		Where("domain = ? AND extension = ?", device.Domain, device.Extension)
	if device.Version > 0 {
		query = query.Where("version = ?", device.Version)
	}
	result := query.Updates(map[string]any{
		"display_name":     device.DisplayName,
		"password":         device.Password,
		"call_timeout":     device.CallTimeout,
		"contact":          device.Contact,
		"user_context":     device.UserContext,
		"caller_id_name":   device.CallerIDName,
		"caller_id_number": device.CallerIDNumber,
		"enabled":          device.Enabled,
		"version":          gorm.Expr("version + 1"),
	})
	if result.Error != nil {
		return fmt.Errorf("update device %s/%s: %w", device.Domain, device.Extension, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var row model.Device
	if err := r.db.WithContext(ctx).Select("version").
		Where("domain = ? AND extension = ?", device.Domain, device.Extension).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDeviceNotFound
		}
		return fmt.Errorf("check device %s/%s: %w", device.Domain, device.Extension, err)
	}
	if device.Version > 0 {
		return ErrVersionConflict
	}
	return nil
}

// ensureNoTrunkConflict prevents a device extension from colliding with a
// remote-register trunk username in the same directory domain.
func (r *DeviceRepository) ensureNoTrunkConflict(ctx context.Context, domain, extension string) error {
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.Trunk{}).
		Where("domain = ? AND mode = ? AND register_user = ?", domain, string(TrunkModeRemoteRegister), extension).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check trunk user conflict %s/%s: %w", domain, extension, err)
	}
	if count > 0 {
		return ErrDirectoryUserExists
	}
	return nil
}

func (r *DeviceRepository) DeleteDevice(ctx context.Context, domain, extension string) error {
	domain = normalizeFlowDomain(domain)
	extension = strings.TrimSpace(extension)
	result := r.db.WithContext(ctx).
		Where("domain = ? AND extension = ?", domain, extension).
		Delete(&model.Device{})
	if result.Error != nil {
		return fmt.Errorf("delete device %s/%s: %w", domain, extension, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrDeviceNotFound
	}
	return nil
}

func (r *DeviceRepository) ListAllDevices(ctx context.Context) ([]Device, error) {
	var rows []model.Device
	if err := r.db.WithContext(ctx).Order("domain, extension").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all devices: %w", err)
	}
	return devicesFromModels(rows), nil
}

func deviceFromModel(row model.Device) Device {
	return Device{
		Domain:         row.Domain,
		Extension:      row.Extension,
		DisplayName:    row.DisplayName,
		Password:       row.Password,
		CallTimeout:    row.CallTimeout,
		Contact:        row.Contact,
		UserContext:    row.UserContext,
		CallerIDName:   row.CallerIDName,
		CallerIDNumber: row.CallerIDNumber,
		Enabled:        row.Enabled,
		Version:        row.Version,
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
		Extension:      device.Extension,
		DisplayName:    device.DisplayName,
		Password:       device.Password,
		CallTimeout:    device.CallTimeout,
		Contact:        device.Contact,
		UserContext:    device.UserContext,
		CallerIDName:   device.CallerIDName,
		CallerIDNumber: device.CallerIDNumber,
		Enabled:        device.Enabled,
		Version:        1,
	}
}
