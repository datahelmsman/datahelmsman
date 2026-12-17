package bootstrap

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// A first start has no account when the app is built; the connections.json of
// an earlier version must still arrive once the local user exists.
func TestFirstStartImportsTheLegacyFile(t *testing.T) {
	dir := t.TempDir()
	legacy := `[{"name":"Notes","kind":"sqlite","uri":"/tmp/notes.db"}]`
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Dir: dir, SQLiteDir: sqldb.AnyDir}
	app, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close(t.Context()) }()
	if got := len(app.Pool.VisibleConnections(service.Principal{ID: "nobody"})); got != 0 {
		t.Fatalf("before the local user exists nothing is imported, got %d", got)
	}
	id, err := app.LocalUser()
	if err != nil {
		t.Fatal(err)
	}
	views := app.Pool.VisibleConnections(service.Principal{ID: id})
	if len(views) != 1 || views[0].Name != "Notes" {
		t.Fatalf("connections after the first start = %+v", views)
	}
}
