// Command go-mymongo-admin serves a web admin UI for MongoDB servers.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("go-mymongo-admin failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	connections, err := cfg.Connections()
	if err != nil {
		return err
	}
	pool := service.NewPool(connections, cfg.PageSize)
	pool.UseStore(config.NewStoreAt(cfg.StorePath()), cfg.FixedConnections(connections)...)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server := &http.Server{
		Addr: cfg.Listen,
		Handler: web.New(pool, web.Options{
			Auth:         cfg.Auth,
			Username:     cfg.Username,
			Password:     cfg.Password,
			BaseURL:      cfg.BaseURL,
			HealthPath:   cfg.HealthPath,
			MaxPropSize:  cfg.MaxPropSize,
			MaxBodyBytes: cfg.MaxBodyBytes,
			ReadOnly:     cfg.ReadOnly,
			NoDelete:     cfg.NoDelete,
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Listen)

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = server.Shutdown(shutdownCtx)
	if closeErr := pool.Close(shutdownCtx); closeErr != nil {
		slog.Warn("close MongoDB clients", "error", closeErr)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
