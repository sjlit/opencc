package bootstrap

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/directory"
	"github.com/sjlit/opencc/internal/lease"
	"github.com/sjlit/opencc/internal/telephony/registry"
)

func stateBackend(cfg *config.Config) string {
	backend := "memory"
	if cfg != nil {
		backend = strings.ToLower(strings.TrimSpace(cfg.State.Backend))
	}
	if backend == "" {
		backend = "memory"
	}
	return backend
}

// NewRegistrationStore builds the configured registration backend. Memory is
// the default and keeps the existing single-process behavior.
func NewRegistrationStore(ctx context.Context, cfg *config.Config, logger *slog.Logger) (registry.RegistrationStore, io.Closer, error) {
	backend := stateBackend(cfg)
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

// NewDirectoryStore builds the configured shared directory backend. Memory is
// the default and preserves the single-process behavior.
func NewDirectoryStore(ctx context.Context, cfg *config.Config, logger *slog.Logger) (directory.DirectoryStore, io.Closer, error) {
	backend := stateBackend(cfg)
	switch backend {
	case "memory":
		return directory.NewMemoryDirectoryStore(), nil, nil
	case "redis":
		store, err := directory.NewRedisDirectoryStore(ctx, directory.RedisDirectoryOptions{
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
			return nil, nil, fmt.Errorf("initialize directory store: %w", err)
		}
		if logger != nil {
			logger.Info("directory state store initialized", "backend", "redis", "addr", cfg.State.Redis.Addr, "key_prefix", cfg.State.Redis.KeyPrefix)
		}
		return store, store, nil
	default:
		return nil, nil, fmt.Errorf("unsupported state backend %q", backend)
	}
}

// NewOwnershipStore builds the configured node ownership backend.
func NewOwnershipStore(ctx context.Context, cfg *config.Config, logger *slog.Logger) (lease.OwnershipStore, io.Closer, error) {
	backend := stateBackend(cfg)
	switch backend {
	case "memory":
		return lease.NewMemoryOwnershipStore(), nil, nil
	case "redis":
		store, err := lease.NewRedisOwnershipStore(ctx, lease.RedisOwnershipOptions{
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
			return nil, nil, fmt.Errorf("initialize ownership store: %w", err)
		}
		if logger != nil {
			logger.Info("node ownership store initialized", "backend", "redis", "addr", cfg.State.Redis.Addr, "key_prefix", cfg.State.Redis.KeyPrefix)
		}
		return store, store, nil
	default:
		return nil, nil, fmt.Errorf("unsupported state backend %q", backend)
	}
}

// ResolveInstanceID returns the configured instance id or generates a unique
// startup-scoped id when none is configured.
func ResolveInstanceID(cfg *config.Config) string {
	if cfg != nil {
		if id := strings.TrimSpace(cfg.State.InstanceID); id != "" {
			return id
		}
	}
	host, _ := os.Hostname()
	sanitized := make([]byte, 0, len(host))
	for i := 0; i < len(host); i++ {
		c := host[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			sanitized = append(sanitized, c)
		default:
			sanitized = append(sanitized, '-')
		}
	}
	base := strings.Trim(string(sanitized), "-.")
	if base == "" {
		base = "opencc"
	}
	if len(base) > 40 {
		base = base[:40]
	}
	return base + "-" + uuid.NewString()[:8]
}
