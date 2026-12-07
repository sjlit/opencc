package app

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/httpapi"
)

func TestRunShutdownWithoutNodes(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.Addr = "127.0.0.1:0"
	cfg.HTTP.ShutdownTimeout = config.Duration{Duration: time.Second}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &App{
		cfg:    cfg,
		logger: log,
		api:    httpapi.New(httpapi.Deps{Config: cfg, Logger: log}),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := a.Run(ctx); err != nil {
		t.Fatalf("run failed: %v", err)
	}
}
