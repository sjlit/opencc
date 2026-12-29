package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

func TestNewRejectsInvalidSpoolBeforeStore(t *testing.T) {
	cfg := config.Default()
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.CDR.Writer.SpoolDir = file
	if _, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Fatal("expected invalid spool dir to fail")
	}
}

func TestNewRejectsUnsupportedDatabaseDriver(t *testing.T) {
	cfg := config.Default()
	cfg.CDR.Writer.SpoolDir = ""
	cfg.Database.Driver = "bogus"
	if _, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil || !strings.Contains(err.Error(), "unsupported database driver") {
		t.Fatalf("err=%v", err)
	}
}

func TestNewFailureAfterStoreOpenClosesResources(t *testing.T) {
	dsn := os.Getenv("OPENCC_TEST_DSN")
	if dsn == "" {
		t.Skip("OPENCC_TEST_DSN is not set")
	}
	driver := strings.ToLower(strings.TrimSpace(os.Getenv("OPENCC_TEST_DRIVER")))
	if driver == "" {
		driver = "mysql"
	}
	if driver == "postgresql" {
		driver = "postgres"
	}
	for _, stage := range []string{"store", "cdr"} {
		t.Run(stage, func(t *testing.T) {
			cfg := config.Default()
			cfg.CDR.Writer.SpoolDir = filepath.Join(t.TempDir(), "spool")
			cfg.Database.Driver = driver
			cfg.Database.DSN = dsn
			cfg.Database.MaxOpenConns = 2
			cfg.Database.MaxIdleConns = 1
			cfg.FreeSWITCH.Nodes = nil
			cfg.Telephony.Domains = nil
			cfg.Telephony.DefaultDomain = "default"
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			captured := errors.New("injected failure at " + stage)
			var st *store.Store
			_, err := newWithHooks(context.Background(), cfg, logger, buildHooks{
				stage: func(name string, opened *store.Store) error {
					if name == stage {
						st = opened
						return captured
					}
					return nil
				},
			})
			if !errors.Is(err, captured) {
				t.Fatalf("err=%v, want injected failure", err)
			}
			if st == nil {
				t.Fatal("hook did not observe opened store")
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if pingErr := st.DB().PingContext(ctx); pingErr == nil {
				t.Fatal("store was not closed after failed initialization")
			}
		})
	}
}

type countingCloser struct {
	calls atomic.Int32
}

func (c *countingCloser) Close() error {
	c.calls.Add(1)
	return nil
}

func TestAppCloseIsIdempotent(t *testing.T) {
	registration := &countingCloser{}
	directory := &countingCloser{}
	ownership := &countingCloser{}
	cdr := &countingCloser{}
	a := &App{
		cfg:                  config.Default(),
		logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		registrationStore:    registration,
		directoryStoreCloser: directory,
		ownershipStoreCloser: ownership,
		cdrCloser:            cdr,
	}
	a.close()
	a.close()
	for name, closer := range map[string]*countingCloser{
		"registration": registration,
		"directory":    directory,
		"ownership":    ownership,
		"cdr":          cdr,
	} {
		if got := closer.calls.Load(); got != 1 {
			t.Fatalf("%s closer closed %d times, want 1", name, got)
		}
	}
}
