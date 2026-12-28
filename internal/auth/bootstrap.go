package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/sjlit/opencc/internal/authz"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/identity"
)

var ErrBootstrapRequired = errors.New("no users exist and auth.bootstrap is not configured")

// BootstrapRoleRepository ensures the explicitly configured initial role.
type BootstrapRoleRepository interface {
	EnsureBootstrapRole(ctx context.Context, domain, code, name string, permissions []string) (*identity.Role, error)
}

// Bootstrap creates the first administrator and its role when the users table
// is empty. Existing accounts and roles are never modified.
func Bootstrap(ctx context.Context, users UserRepository, roles BootstrapRoleRepository, cfg config.Bootstrap, logger *slog.Logger) error {
	count, err := users.CountUsers(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	if cfg.Domain == "" || cfg.Username == "" || cfg.Password == "" || cfg.RoleCode == "" || cfg.RoleName == "" || len(cfg.Permissions) == 0 {
		return ErrBootstrapRequired
	}
	if cfg.PrimaryDeviceNumber != "" {
		return fmt.Errorf("bootstrap primary_device_number is not supported; create the device and bind it after startup")
	}
	permissions, err := authz.ExpandBootstrapPermissions(cfg.Permissions)
	if err != nil {
		return fmt.Errorf("bootstrap permissions: %w", err)
	}
	role, err := roles.EnsureBootstrapRole(ctx, cfg.Domain, cfg.RoleCode, cfg.RoleName, permissions)
	if err != nil {
		return fmt.Errorf("bootstrap role: %w", err)
	}
	hash, err := HashPassword(cfg.Password)
	if err != nil {
		return fmt.Errorf("bootstrap password: %w", err)
	}
	if err := users.CreateUser(ctx, identity.User{
		Domain:              cfg.Domain,
		Username:            cfg.Username,
		DisplayName:         cfg.DisplayName,
		PasswordHash:        hash,
		RoleID:              role.ID,
		PrimaryDeviceNumber: cfg.PrimaryDeviceNumber,
		Enabled:             true,
	}); err != nil {
		// Another instance may have won the empty-table bootstrap race.
		if errors.Is(err, identity.ErrUserExists) {
			return nil
		}
		return fmt.Errorf("create bootstrap admin: %w", err)
	}
	if logger != nil {
		logger.Warn("bootstrap administrator created; remove the auth.bootstrap section from config",
			"domain", cfg.Domain,
			"username", cfg.Username,
			"role", cfg.RoleCode,
		)
	}
	return nil
}
