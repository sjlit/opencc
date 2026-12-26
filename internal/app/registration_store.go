package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/telephony/registry"
)

// newRegistrationStore builds the configured registration backend. Memory is
// the default and keeps the existing single-process behavior.
func newRegistrationStore(ctx context.Context, cfg *config.Config, logger *slog.Logger) (registry.RegistrationStore, io.Closer, error) {
	backend := "memory"
	if cfg != nil {
		backend = strings.ToLower(strings.TrimSpace(cfg.State.Backend))
	}
	if backend == "" {
		backend = "memory"
	}
	switch backend {
	case "memory":
		return registry.NewMemoryRegistrationStore(), nil, nil
	case "redis":
		store, err := registry.NewRedisRegistrationStore(ctx, registry.RedisRegistrationStoreOptions{
			Addr:         cfg.State.Redis.Addr,
			Username:     cfg.State.Redis.Username,
			Password:     cfg.State.Redis.Password,
			DB:           cfg.State.Redis.DB,
			KeyPrefix:    cfg.State.Redis.KeyPrefix,
			DialTimeout:  cfg.State.Redis.DialTimeout.Duration,
			ReadTimeout:  cfg.State.Redis.ReadTimeout.Duration,
			WriteTimeout: cfg.State.Redis.WriteTimeout.Duration,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("initialize registration store: %w", err)
		}
		if logger != nil {
			logger.Info("registration state store initialized", "backend", "redis", "addr", cfg.State.Redis.Addr, "key_prefix", cfg.State.Redis.KeyPrefix)
		}
		return store, store, nil
	default:
		return nil, nil, fmt.Errorf("unsupported state backend %q", backend)
	}
}
