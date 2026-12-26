// Command datahelmsman serves a web admin UI for MongoDB servers.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/bootstrap"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/mcpserver"
	"github.com/datahelmsman/datahelmsman/internal/version"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("datahelmsman failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) > 1 && (os.Args[1] == "-version" || os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version.String())
		return nil
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		cfg, err := config.FromEnv()
		if err != nil {
			return err
		}
		return mcpserver.Bridge(cfg.Dir, os.Stdin, os.Stdout)
	}
	desktop := len(os.Args) > 1 && os.Args[1] == "desktop"
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if desktop {
		// One local user, loopback only, a free port, no public sign-up.
		cfg.Listen = "127.0.0.1:0"
		cfg.AllowRegistration = false
		if cfg.SQLiteDir == "" {
			cfg.SQLiteDir = filepath.Join(cfg.Dir, "sqlite")
			if err := os.MkdirAll(cfg.SQLiteDir, 0o700); err != nil {
				return err
			}
		}
	}
	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	app, err := bootstrap.Open(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = app.DB.Close() }()
	accounts, pool, rpID, origin := app.Accounts, app.Pool, app.RPID, app.Origin

	// A server shared by several users must not be a way into its own network.
	pool.SetNetworkGuard(!desktop && !cfg.AllowPrivate)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	options := web.Options{
		Accounts:          accounts,
		AllowRegistration: cfg.AllowRegistration,
		TwoFactor:         true,
		Passkeys:          rpID != "",
		PublicOrigin:      origin,
		SecureCookies:     cfg.SecureCookies(),
		BaseURL:           cfg.BaseURL,
		HealthPath:        cfg.HealthPath,
		TrustedProxy:      cfg.TrustedProxy,
		MaxPropSize:       cfg.MaxPropSize,
		MaxBodyBytes:      cfg.MaxBodyBytes,
		ReadOnly:          cfg.ReadOnly,
		NoDelete:          cfg.NoDelete,
	}
	if !desktop {
		options.Agents = mcpserver.HTTP(pool)
	}
	token := bootstrap.RandomHex(32)
	if desktop {
		userID, err := app.LocalUser()
		if err != nil {
			return err
		}
		options.Desktop = &web.Desktop{Token: token, UserID: userID}
		pool.AllowLocalFiles(cfg.Dir)
		options.AllowRegistration = false
		options.Passkeys = false
		stopAgents := mcpserver.Serve(cfg.Dir, pool, userID)
		defer stopAgents()
	}
	// Streaming handlers extend their own write deadline (web.longWrite).
	server := &http.Server{
		Handler:           web.New(pool, options),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	slog.Info("listening", "addr", listener.Addr().String())
	windowClosed := make(<-chan struct{})
	if desktop {
		start := "http://" + listener.Addr().String() + options.BaseURL + "desktop/start?token=" + token
		windowClosed, err = openWindow(ctx, start, filepath.Join(cfg.Dir, "window-profile"))
		if err != nil {
			return fmt.Errorf("open the window: %w", err)
		}
	}

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	case <-windowClosed:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = server.Shutdown(shutdownCtx)
	if closeErr := app.Close(shutdownCtx); closeErr != nil {
		slog.Warn("close", "error", closeErr)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
