package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
	"github.com/sjlit/opencc/internal/version"
)

type App struct {
	cfg    *config.Config
	logger *slog.Logger
	store  *store.Store
	nodes  *esl.NodeManager
	calls  *telephony.Manager
	api    *httpapi.Server
}

func New(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*App, error) {
	st, err := store.Open(ctx, cfg.Database)
	if err != nil {
		return nil, err
	}
	if err = st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, err
	}

	clients := make([]*esl.Client, 0, len(cfg.FreeSWITCH.Nodes))
	for _, node := range cfg.FreeSWITCH.Nodes {
		if node.Disabled {
			logger.Info("freeswitch node disabled", "node", node.Name)
			continue
		}
		clients = append(clients, esl.NewClient(esl.Options{
			Name:           node.Name,
			Addr:           node.Addr,
			Password:       node.Password,
			EventBuffer:    cfg.FreeSWITCH.EventBuffer,
			WriterPool:     cfg.FreeSWITCH.WriterPool,
			CommandTimeout: cfg.FreeSWITCH.CommandTimeout.Duration,
			ReconnectMin:   cfg.FreeSWITCH.ReconnectMin.Duration,
			ReconnectMax:   cfg.FreeSWITCH.ReconnectMax.Duration,
			Logger:         logger,
		}))
	}
	nodes := esl.NewNodeManager(logger, cfg.FreeSWITCH.EventBuffer, clients...)
	calls := telephony.NewManager(ctx, logger)
	api := httpapi.New(cfg, logger, nodes, calls, st)

	return &App{
		cfg:    cfg,
		logger: logger,
		store:  st,
		nodes:  nodes,
		calls:  calls,
		api:    api,
	}, nil
}

func (a *App) Run(ctx context.Context) error {
	if a.nodes != nil {
		if err := a.nodes.Start(ctx); err != nil {
			a.close()
			return fmt.Errorf("start esl nodes: %w", err)
		}
	}
	if a.calls != nil && a.nodes != nil {
		go a.calls.Run(ctx, a.nodes.Events())
	}

	srv := &http.Server{
		Addr:         a.cfg.HTTP.Addr,
		Handler:      a.api.Handler(),
		ReadTimeout:  a.cfg.HTTP.ReadTimeout.Duration,
		WriteTimeout: a.cfg.HTTP.WriteTimeout.Duration,
		IdleTimeout:  a.cfg.HTTP.IdleTimeout.Duration,
	}

	ln, err := net.Listen("tcp", a.cfg.HTTP.Addr)
	if err != nil {
		a.close()
		return fmt.Errorf("listen %s: %w", a.cfg.HTTP.Addr, err)
	}
	a.logger.Info("opencc starting", "addr", a.cfg.HTTP.Addr, "version", version.String())

	errCh := make(chan error, 1)
	go func() {
		serveErr := srv.Serve(ln)
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		a.logger.Info("opencc shutting down")
	case serveErr := <-errCh:
		if serveErr != nil {
			a.close()
			return serveErr
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.cfg.HTTP.ShutdownTimeout.Duration)
	defer cancel()
	if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
		a.logger.Warn("http shutdown failed", "error", shutdownErr)
	}
	a.close()
	return nil
}

func (a *App) close() {
	// Stop event ingestion first, then drain call actors, and finally close
	// the database. CDR flushing in later stages relies on this order.
	if a.nodes != nil {
		a.nodes.Close()
	}
	if a.calls != nil {
		a.calls.Close()
	}
	if a.store != nil {
		_ = a.store.Close()
	}
}
