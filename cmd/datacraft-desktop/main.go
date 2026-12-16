// Command datacraft-desktop shows DataCraft in a native window (Wails). It is
// the single-user desktop edition: no listener, no sign-in page.
package main

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("datacraft-desktop failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	cfg.AllowRegistration = false
	if cfg.SQLiteDir == "" {
		cfg.SQLiteDir = filepath.Join(cfg.Dir, "sqlite")
		if err := os.MkdirAll(cfg.SQLiteDir, 0o700); err != nil {
			return err
		}
	}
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
	accounts, err := auth.New(db, auth.Options{Box: box})
	if err != nil {
		return err
	}
	pool := service.NewPool(cfg.EnvConnections(), cfg.PageSize)
	pool.SetSQLiteDir(cfg.SQLiteDir)
	if err := pool.UseStore(db, box); err != nil {
		return err
	}
	userID, err := localUser(accounts)
	if err != nil {
		return err
	}
	handler := web.New(pool, web.Options{
		Accounts:     accounts,
		BaseURL:      "/",
		MaxBodyBytes: cfg.MaxBodyBytes,
		MaxPropSize:  cfg.MaxPropSize,
		Desktop:      &web.Desktop{UserID: userID, Embedded: true},
	})
	return wails.Run(&options.App{
		Title:       "DataCraft",
		Width:       1500,
		Height:      950,
		AssetServer: &assetserver.Options{Handler: handler},
	})
}

func localUser(accounts *auth.Service) (string, error) {
	if admin, ok := accounts.FirstAdmin(); ok {
		return admin.ID, nil
	}
	user, err := accounts.Register("local@datacraft.local", "local-desktop-"+os.Getenv("USER")+"-ignored")
	return user.ID, err
}
