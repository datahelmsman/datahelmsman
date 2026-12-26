// Package bootstrap builds the parts every DataHelmsman program needs (embedded
// database, encryption box, accounts, connection pool) from a Config, so the
// server and the desktop window start from the same code.
package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

// LocalEmail is the single account of the desktop editions.
const LocalEmail = "local@datahelmsman.local"

// App holds the shared services.
type App struct {
	Config   config.Config
	DB       *store.Store
	Accounts *auth.Service
	Pool     *service.Pool
	// RPID and Origin are the passkey relying party; empty when passkeys are off.
	RPID, Origin string
}

// Open opens the database and builds accounts and pool.
func Open(cfg config.Config) (*App, error) {
	db, err := store.Open(cfg.DatabasePath())
	if err != nil {
		return nil, err
	}
	app, err := build(cfg, db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return app, nil
}

func build(cfg config.Config, db *store.Store) (*App, error) {
	key, err := secret.LoadKey(cfg.SecretKey, cfg.KeyPath())
	if err != nil {
		return nil, err
	}
	box, err := secret.NewBox(key)
	if err != nil {
		return nil, err
	}
	options := auth.Options{AllowRegistration: cfg.AllowRegistration, Box: box}
	rpID, origin, err := cfg.WebAuthn()
	if err != nil {
		return nil, err
	}
	if rpID != "" {
		options.WebAuthn = &auth.WebAuthnConfig{RPID: rpID, Name: "DataHelmsman", Origins: []string{origin}}
	}
	accounts, err := auth.New(db, options)
	if err != nil {
		return nil, err
	}
	pool := service.NewPool(cfg.EnvConnections(), cfg.PageSize)
	pool.SetSQLiteDir(cfg.SQLiteDir)
	pool.SetLimits(cfg.ReadOnly, cfg.NoDelete)
	if err := pool.UseStore(db, box); err != nil {
		return nil, err
	}
	app := &App{Config: cfg, DB: db, Accounts: accounts, Pool: pool, RPID: rpID, Origin: origin}
	if admin, ok := accounts.FirstAdmin(); ok {
		app.importLegacy(admin)
	}
	return app, nil
}

// importLegacy moves a leftover connections.json to the given admin.
func (a *App) importLegacy(admin store.User) {
	if imported, err := a.Pool.ImportLegacy(a.Config.LegacyPath(), admin.ID); err != nil {
		slog.Warn("import connections.json", "error", err)
	} else if imported > 0 {
		slog.Info("imported connections.json as shared connections", "count", imported, "owner", admin.Email)
	}
}

// Close releases the clients and the database.
func (a *App) Close(ctx context.Context) error {
	err := a.Pool.Close(ctx)
	if closeErr := a.DB.Close(); err == nil {
		err = closeErr
	}
	return err
}

// LocalUser returns the id of the single local account, creating it on the
// first start. Its password is random and never shown.
func (a *App) LocalUser() (string, error) {
	if admin, ok := a.Accounts.FirstAdmin(); ok {
		return admin.ID, nil
	}
	user, err := a.Accounts.Register(LocalEmail, RandomHex(24))
	if err != nil {
		return "", fmt.Errorf("create the local user: %w", err)
	}
	// A first start has no admin when New runs, so a leftover file waits until now.
	a.importLegacy(user)
	return user.ID, nil
}

// RandomHex returns n random bytes as hex.
func RandomHex(n int) string {
	buffer := make([]byte, n)
	if _, err := rand.Read(buffer); err != nil {
		panic(err) // crypto/rand failing is unrecoverable
	}
	return hex.EncodeToString(buffer)
}
