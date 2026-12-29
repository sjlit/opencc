package bootstrap

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
)

func TestStoreConstructorsDefaultToMemory(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []*config.Config{nil, config.Default(), func() *config.Config {
		c := config.Default()
		c.State.Backend = " MEMORY "
		return c
	}()} {
		reg, regCloser, err := NewRegistrationStore(ctx, cfg, nil)
		if err != nil || reg == nil || regCloser != nil {
			t.Fatalf("registration store cfg=%v: store=%v closer=%v err=%v", cfg, reg, regCloser, err)
		}
		dir, dirCloser, err := NewDirectoryStore(ctx, cfg, nil)
		if err != nil || dir == nil || dirCloser != nil {
			t.Fatalf("directory store cfg=%v: store=%v closer=%v err=%v", cfg, dir, dirCloser, err)
		}
		own, ownCloser, err := NewOwnershipStore(ctx, cfg, nil)
		if err != nil || own == nil || ownCloser != nil {
			t.Fatalf("ownership store cfg=%v: store=%v closer=%v err=%v", cfg, own, ownCloser, err)
		}
	}
}

func TestStoreConstructorsRejectUnsupportedBackend(t *testing.T) {
	cfg := config.Default()
	cfg.State.Backend = "bogus"
	ctx := context.Background()
	if _, _, err := NewRegistrationStore(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "unsupported state backend") {
		t.Fatalf("registration store err=%v", err)
	}
	if _, _, err := NewDirectoryStore(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "unsupported state backend") {
		t.Fatalf("directory store err=%v", err)
	}
	if _, _, err := NewOwnershipStore(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "unsupported state backend") {
		t.Fatalf("ownership store err=%v", err)
	}
}

func TestStoreConstructorsRedisFailure(t *testing.T) {
	cfg := config.Default()
	cfg.State.Backend = "redis"
	cfg.State.Redis.Addr = "127.0.0.1:1"
	cfg.State.Redis.DialTimeout = config.Duration{Duration: 50 * time.Millisecond}
	cfg.State.Redis.ReadTimeout = config.Duration{Duration: 50 * time.Millisecond}
	cfg.State.Redis.WriteTimeout = config.Duration{Duration: 50 * time.Millisecond}
	ctx := context.Background()
	if _, _, err := NewRegistrationStore(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "initialize registration store") {
		t.Fatalf("registration store err=%v", err)
	}
	if _, _, err := NewDirectoryStore(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "initialize directory store") {
		t.Fatalf("directory store err=%v", err)
	}
	if _, _, err := NewOwnershipStore(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "initialize ownership store") {
		t.Fatalf("ownership store err=%v", err)
	}
}

func TestResolveInstanceIDConfigured(t *testing.T) {
	cfg := config.Default()
	cfg.State.InstanceID = "  node-a  "
	if got := ResolveInstanceID(cfg); got != "node-a" {
		t.Fatalf("ResolveInstanceID = %q", got)
	}
}

func TestResolveInstanceIDGenerated(t *testing.T) {
	cfg := config.Default()
	cfg.State.InstanceID = ""
	got := ResolveInstanceID(cfg)
	idx := strings.LastIndex(got, "-")
	if idx <= 0 || idx == len(got)-1 {
		t.Fatalf("unexpected generated id %q", got)
	}
	suffix := got[idx+1:]
	if len(suffix) != 8 {
		t.Fatalf("suffix %q has length %d", suffix, len(suffix))
	}
	for _, r := range suffix {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			t.Fatalf("suffix %q is not hex", suffix)
		}
	}
	if other := ResolveInstanceID(cfg); got == other {
		t.Fatalf("generated ids should differ: %q", got)
	}
}
