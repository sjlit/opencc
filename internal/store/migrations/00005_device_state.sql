-- Device runtime state is owned by telephony.DeviceRegistry. The old devices.status
-- column would create a second, stale source of truth; configuration stays in
-- devices, runtime state does not.
-- +goose Up
ALTER TABLE devices DROP COLUMN status;

-- +goose Down
ALTER TABLE devices ADD COLUMN status VARCHAR(32) NOT NULL DEFAULT 'unavailable';
