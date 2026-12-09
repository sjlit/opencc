package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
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
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type DeviceRepository struct {
	db *sql.DB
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
	device, err := scanDevice(r.db.QueryRowContext(ctx, `
SELECT domain, extension, display_name, password, call_timeout, contact,
       user_context, caller_id_name, caller_id_number, enabled, created_at, updated_at
FROM devices
WHERE domain = ? AND extension = ?
LIMIT 1`, domain, extension))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDeviceNotFound
		}
		return nil, fmt.Errorf("get device %s/%s: %w", domain, extension, err)
	}
	return device, nil
}

func (r *DeviceRepository) ListDevices(ctx context.Context, domain string) ([]Device, error) {
	domain = normalizeFlowDomain(domain)
	rows, err := r.db.QueryContext(ctx, `
SELECT domain, extension, display_name, password, call_timeout, contact,
       user_context, caller_id_name, caller_id_number, enabled, created_at, updated_at
FROM devices
WHERE domain = ?
ORDER BY extension`, domain)
	if err != nil {
		return nil, fmt.Errorf("list devices %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]Device, 0)
	for rows.Next() {
		device, err := scanDevice(rows)
		if err != nil {
			return nil, fmt.Errorf("scan device %s: %w", domain, err)
		}
		result = append(result, *device)
	}
	return result, rows.Err()
}

// CountDevices reports how many device rows exist for a domain, including
// disabled rows. It lets the directory provider distinguish "domain not
// migrated yet" from "user disabled/removed".
func (r *DeviceRepository) CountDevices(ctx context.Context, domain string) (int64, error) {
	domain = normalizeFlowDomain(domain)
	var count int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM devices WHERE domain = ?`, domain,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count devices %s: %w", domain, err)
	}
	return count, nil
}

func (r *DeviceRepository) CreateDevice(ctx context.Context, device Device) error {
	device.Domain = normalizeFlowDomain(device.Domain)
	device.Extension = strings.TrimSpace(device.Extension)
	_, err := r.db.ExecContext(ctx, `
INSERT INTO devices
(domain, extension, display_name, password, call_timeout, contact,
 user_context, caller_id_name, caller_id_number, enabled)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		device.Domain, device.Extension, device.DisplayName, device.Password,
		device.CallTimeout, device.Contact, device.UserContext,
		device.CallerIDName, device.CallerIDNumber, boolInt(device.Enabled))
	if err != nil {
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
	result, err := r.db.ExecContext(ctx, `
UPDATE devices
SET display_name = ?, password = ?, call_timeout = ?, contact = ?,
    user_context = ?, caller_id_name = ?, caller_id_number = ?, enabled = ?
WHERE domain = ? AND extension = ?`,
		device.DisplayName, device.Password, device.CallTimeout, device.Contact,
		device.UserContext, device.CallerIDName, device.CallerIDNumber, boolInt(device.Enabled),
		device.Domain, device.Extension)
	if err != nil {
		return fmt.Errorf("update device %s/%s: %w", device.Domain, device.Extension, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows > 0 {
		return nil
	}
	var exists int
	if err := r.db.QueryRowContext(ctx, `
SELECT 1 FROM devices WHERE domain = ? AND extension = ? LIMIT 1`,
		device.Domain, device.Extension).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDeviceNotFound
		}
		return fmt.Errorf("check device %s/%s: %w", device.Domain, device.Extension, err)
	}
	return nil
}

func (r *DeviceRepository) DeleteDevice(ctx context.Context, domain, extension string) error {
	domain = normalizeFlowDomain(domain)
	extension = strings.TrimSpace(extension)
	result, err := r.db.ExecContext(ctx, `
DELETE FROM devices WHERE domain = ? AND extension = ?`, domain, extension)
	if err != nil {
		return fmt.Errorf("delete device %s/%s: %w", domain, extension, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrDeviceNotFound
	}
	return nil
}

func scanDevice(row rowScanner) (*Device, error) {
	var (
		device  Device
		enabled int
	)
	if err := row.Scan(
		&device.Domain, &device.Extension, &device.DisplayName, &device.Password,
		&device.CallTimeout, &device.Contact, &device.UserContext,
		&device.CallerIDName, &device.CallerIDNumber, &enabled,
		&device.CreatedAt, &device.UpdatedAt,
	); err != nil {
		return nil, err
	}
	device.Enabled = enabled != 0
	return &device, nil
}
