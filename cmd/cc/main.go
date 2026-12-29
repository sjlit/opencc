package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/sjlit/opencc/internal/app"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/logger"
)

func main() {
	var configPath string
	flag.StringVar(&configPath, "config", "", "config file path")
	flag.Parse()

	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	log := logger.New(logger.Options{Level: cfg.Log.Level, Format: cfg.Log.Format})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	application, err := app.New(ctx, cfg, log)
	if err != nil {
		log.Error("init app failed", "error", err)
		os.Exit(1)
	}
	if err = application.Run(ctx); err != nil {
		log.Error("run app failed", "error", err)
		os.Exit(1)
	}
}
