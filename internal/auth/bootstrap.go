package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

var ErrBootstrapRequired = errors.New("no users exist and auth.bootstrap is not configured")

// Bootstrap creates the first administrator when the users table is empty.
// Existing accounts are never modified.
func Bootstrap(ctx context.Context, users UserRepository, cfg config.Bootstrap, logger *slog.Logger) error {
	count, err := users.CountUsers(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	if cfg.Domain == "" || cfg.Username == "" || cfg.Password == "" {
		return ErrBootstrapRequired
	}
	if cfg.PrimaryDeviceNumber != "" {
		return fmt.Errorf("bootstrap primary_device_number is not supported; create the device and bind it after startup")
	}
	hash, err := HashPassword(cfg.Password)
	if err != nil {
		return fmt.Errorf("bootstrap password: %w", err)
	}
	if err := users.CreateUser(ctx, store.User{
		Domain:              cfg.Domain,
		Username:            cfg.Username,
		DisplayName:         cfg.DisplayName,
		PasswordHash:        hash,
		Role:                store.UserRoleAdmin,
		PrimaryDeviceNumber: cfg.PrimaryDeviceNumber,
		Enabled:             true,
	}); err != nil {
		// Another instance may have won the empty-table bootstrap race.
		if errors.Is(err, store.ErrUserExists) {
			return nil
		}
		return fmt.Errorf("create bootstrap admin: %w", err)
	}
	if logger != nil {
		logger.Warn("bootstrap administrator created; remove the auth.bootstrap section from config",
			"domain", cfg.Domain,
			"username", cfg.Username,
		)
	}
	return nil
}
