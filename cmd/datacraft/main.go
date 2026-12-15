// Command datacraft serves a web admin UI for MongoDB servers.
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

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("datacraft failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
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

	db, err := store.Open(cfg.DatabasePath())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	key, err := secret.LoadKey(cfg.SecretKey, cfg.KeyPath())
	if err != nil {
		return err
	}
	box, err := secret.NewBox(key)
	if err != nil {
		return err
	}
	authOptions := auth.Options{AllowRegistration: cfg.AllowRegistration, Box: box}
	rpID, origin, err := cfg.WebAuthn()
	if err != nil {
		return err
	}
	if rpID != "" {
		authOptions.WebAuthn = &auth.WebAuthnConfig{RPID: rpID, Name: "DataCraft", Origins: []string{origin}}
	}
	accounts, err := auth.New(db, authOptions)
	if err != nil {
		return err
	}
	pool := service.NewPool(cfg.EnvConnections(), cfg.PageSize)
	pool.SetSQLiteDir(cfg.SQLiteDir)
	if err := pool.UseStore(db, box); err != nil {
		return err
	}
	if admin, ok := accounts.FirstAdmin(); ok {
		if imported, err := pool.ImportLegacy(cfg.LegacyPath(), admin.ID); err != nil {
			slog.Warn("import connections.json", "error", err)
		} else if imported > 0 {
			slog.Info("imported connections.json as shared connections", "count", imported, "owner", admin.Email)
		}
	}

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
		MaxPropSize:       cfg.MaxPropSize,
		MaxBodyBytes:      cfg.MaxBodyBytes,
		ReadOnly:          cfg.ReadOnly,
		NoDelete:          cfg.NoDelete,
	}
	token := randomHex(32)
	if desktop {
		userID, err := desktopUser(accounts)
		if err != nil {
			return err
		}
		options.Desktop = &web.Desktop{Token: token, UserID: userID}
		options.AllowRegistration = false
		options.Passkeys = false
	}
	server := &http.Server{Handler: web.New(pool, options), ReadHeaderTimeout: 10 * time.Second}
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
	if closeErr := pool.Close(shutdownCtx); closeErr != nil {
		slog.Warn("close MongoDB clients", "error", closeErr)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
