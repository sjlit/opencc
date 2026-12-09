-- +goose Up
-- Enforce one non-empty extension per user in a domain. Empty extensions are
-- allowed for multiple accounts (for example admins without a softphone).
ALTER TABLE users
    ADD COLUMN extension_key VARCHAR(64) GENERATED ALWAYS AS (NULLIF(extension, '')) STORED;
ALTER TABLE users
    ADD UNIQUE KEY uk_users_domain_extension_key (domain, extension_key);

-- +goose Down
ALTER TABLE users DROP INDEX uk_users_domain_extension_key;
ALTER TABLE users DROP COLUMN extension_key;
