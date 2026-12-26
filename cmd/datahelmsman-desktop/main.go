// Command datahelmsman-desktop shows DataHelmsman in a native window (Wails). It is
// the single-user desktop edition: no listener, no sign-in page. The web
// handler is the same one the server uses.
package main

import (
	"context"
	_ "embed"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/datahelmsman/datahelmsman/internal/bootstrap"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/mcpserver"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

//go:embed icon.png
var windowIcon []byte

func main() {
	if err := run(); err != nil {
		slog.Error("datahelmsman-desktop failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		return mcpserver.Bridge(cfg.Dir, os.Stdin, os.Stdout)
	}
	cfg.AllowRegistration = false
	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	cfg.PublicURL = "" // no passkeys without an address
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	if cfg.SQLiteDir == "" {
		// Single user on their own machine: any SQLite file by its full path.
		cfg.SQLiteDir = sqldb.AnyDir
	}
	app, err := bootstrap.Open(cfg)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := app.Close(ctx); err != nil {
			slog.Warn("close", "error", err)
		}
	}()
	app.Pool.AllowLocalFiles(cfg.Dir)
	userID, err := app.LocalUser()
	if err != nil {
		return err
	}
	// Deferred after app.Close, so agents are gone before the pool is.
	stopAgents := mcpserver.Serve(cfg.Dir, app.Pool, userID)
	defer stopAgents()
	handler := web.New(app.Pool, web.Options{
		Accounts:     app.Accounts,
		BaseURL:      "/",
		MaxBodyBytes: cfg.MaxBodyBytes,
		MaxPropSize:  cfg.MaxPropSize,
		ReadOnly:     cfg.ReadOnly,
		NoDelete:     cfg.NoDelete,
		Desktop:      &web.Desktop{UserID: userID, Embedded: true},
	})

	var window context.Context
	state := loadWindowState(cfg.Dir)
	script := testScript() // empty unless built with -tags testhook
	return wails.Run(&options.App{
		Title:            "DataHelmsman",
		Width:            state.Width,
		Height:           state.Height,
		MinWidth:         800,
		MinHeight:        500,
		BackgroundColour: &options.RGBA{R: 36, G: 39, B: 58, A: 255}, // Macchiato base, no white flash
		AssetServer:      &assetserver.Options{Handler: downloads(func() context.Context { return window }, followRedirects(handler))},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "io.github.datahelmsman.desktop",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if window != nil {
					runtime.WindowUnminimise(window)
					runtime.Show(window)
				}
			},
		},
		Linux:     &linux.Options{Icon: windowIcon, ProgramName: "datahelmsman"},
		OnStartup: func(ctx context.Context) { window = ctx },
		OnDomReady: func(ctx context.Context) {
			if state.Placed {
				runtime.WindowSetPosition(ctx, state.X, state.Y)
				state.Placed = false // only on the first load
			}
			if script != "" {
				if code, err := os.ReadFile(filepath.Clean(script)); err == nil {
					runtime.WindowExecJS(ctx, string(code))
				}
			}
		},
		OnBeforeClose: func(ctx context.Context) bool {
			width, height := runtime.WindowGetSize(ctx)
			x, y := runtime.WindowGetPosition(ctx)
			saveWindowState(cfg.Dir, windowState{Width: width, Height: height, X: x, Y: y, Placed: true})
			return false
		},
	})
}
