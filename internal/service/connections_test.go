package service_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

var (
	alice = service.Principal{ID: "alice"}
	bob   = service.Principal{ID: "bob"}
	root  = service.Principal{ID: "root", Admin: true}
)

func managed(t *testing.T) (*service.Pool, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := secret.NewBox(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	pool := service.NewPool([]config.Connection{{ID: "default", Name: "default", URI: "mongodb://env:1", Shared: true}}, 10)
	t.Cleanup(func() { _ = pool.Close(t.Context()) })
	if err := pool.UseStore(db, box); err != nil {
		t.Fatal(err)
	}
	return pool, db, dir
}

func managedBox(t *testing.T) *secret.Box {
	t.Helper()
	box, err := secret.NewBox(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func names(views []service.ConnectionView) []string {
	var out []string
	for _, v := range views {
		out = append(out, v.Name)
	}
	return out
}

func idOf(t *testing.T, pool *service.Pool, pr service.Principal, name string) string {
	t.Helper()
	for _, v := range pool.VisibleConnections(pr) {
		if v.Name == name {
			return v.ID
		}
	}
	t.Fatalf("%s cannot see %q", pr.ID, name)
	return ""
}

func TestPrivateSharedAndEnvironmentConnections(t *testing.T) {
	pool, _, _ := managed(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.AddConnection(alice, config.Connection{Name: "alice-private", URI: "mongodb://a:1"}))
	must(pool.AddConnection(alice, config.Connection{Name: "alice-shared", URI: "mongodb://a:2", Shared: true}))
	must(pool.AddConnection(bob, config.Connection{Name: "bob-private", URI: "mongodb://b:1"}))

	if got := names(pool.VisibleConnections(alice)); strings.Join(got, ",") != "alice-private,alice-shared,default" {
		t.Errorf("alice sees %v", got)
	}
	if got := names(pool.VisibleConnections(bob)); strings.Join(got, ",") != "alice-shared,bob-private,default" {
		t.Errorf("bob sees %v", got)
	}
	if got := names(pool.VisibleConnections(root)); strings.Join(got, ",") != "alice-shared,default" {
		t.Errorf("admin uses %v (private connections of others must stay private)", got)
	}
	all, err := pool.AllConnections(root)
	if err != nil || len(all) != 4 {
		t.Errorf("admin overview = %d, %v", len(all), err)
	}
	if _, err := pool.AllConnections(alice); !errors.Is(err, service.ErrNotAllowed) {
		t.Errorf("overview as user = %v", err)
	}

	private := idOf(t, pool, alice, "alice-private")
	for _, test := range []struct {
		who  service.Principal
		want bool
	}{{alice, true}, {bob, false}, {root, false}} {
		if got := pool.CanUse(test.who, private); got != test.want {
			t.Errorf("%s CanUse(private) = %v", test.who.ID, got)
		}
	}
	if pool.CanUse(bob, "no-such-id") {
		t.Error("unknown id usable")
	}
}

func TestEditAndDeleteRights(t *testing.T) {
	pool, db, _ := managed(t)
	_ = pool.AddConnection(alice, config.Connection{Name: "mine", URI: "mongodb://a:1", Shared: true})
	_ = pool.AddConnection(alice, config.Connection{Name: "secret", URI: "mongodb://a:2"})
	shared, private := idOf(t, pool, alice, "mine"), idOf(t, pool, alice, "secret")

	if err := pool.UpdateConnection(bob, shared, "mongodb://evil:1", false, false); !errors.Is(err, service.ErrNotAllowed) {
		t.Errorf("bob edits shared = %v", err)
	}
	if err := pool.UpdateConnection(bob, private, "", false, false); !errors.Is(err, service.ErrUnknownConnection) {
		t.Errorf("bob edits private = %v", err)
	}
	if err := pool.UpdateConnection(root, shared, "", false, false); !errors.Is(err, service.ErrNotAllowed) {
		t.Errorf("admin edits foreign = %v", err)
	}
	if err := pool.UpdateConnection(alice, shared, "", true, false); err != nil {
		t.Fatal(err)
	}
	saved, _ := db.Connections()
	var found store.Connection
	for _, c := range saved {
		if c.ID == shared {
			found = c
		}
	}
	if found.Shared || !found.ReadOnly || strings.Contains(found.URI, "a:1") {
		t.Errorf("stored = %+v (uri must be sealed)", found)
	}
	if err := pool.UpdateConnection(alice, shared, "http://nope", true, false); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("bad uri = %v", err)
	}

	if err := pool.RemoveConnection(bob, shared); !errors.Is(err, service.ErrUnknownConnection) {
		t.Errorf("bob removes alice's now-private connection = %v", err)
	}
	_ = pool.UpdateConnection(alice, shared, "", true, true)
	if err := pool.RemoveConnection(bob, shared); !errors.Is(err, service.ErrNotAllowed) {
		t.Errorf("bob removes shared = %v", err)
	}
	if err := pool.RemoveConnection(root, private); err != nil {
		t.Errorf("admin removes foreign private = %v", err)
	}
	if err := pool.RemoveConnection(alice, shared); err != nil {
		t.Errorf("owner removes = %v", err)
	}
	if left, _ := db.Connections(); len(left) != 0 {
		t.Errorf("store still holds %d", len(left))
	}
	if err := pool.RemoveConnection(root, "default"); !errors.Is(err, service.ErrConnectionFixed) {
		t.Errorf("remove environment connection = %v", err)
	}
	if err := pool.UpdateConnection(alice, "default", "mongodb://x:1", false, false); !errors.Is(err, service.ErrConnectionFixed) {
		t.Errorf("edit environment connection = %v", err)
	}
}

func TestNamesAreUniquePerOwner(t *testing.T) {
	pool, _, _ := managed(t)
	if err := pool.AddConnection(alice, config.Connection{Name: "prod", URI: "mongodb://a:1"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.AddConnection(alice, config.Connection{Name: "prod", URI: "mongodb://a:2"}); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("duplicate = %v", err)
	}
	if err := pool.AddConnection(bob, config.Connection{Name: "prod", URI: "mongodb://b:1"}); err != nil {
		t.Errorf("same name for another user = %v", err)
	}
	if err := pool.AddConnection(alice, config.Connection{Name: "x", URI: "http://x"}); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("bad uri = %v", err)
	}
}

func TestConnectionsSurviveARestart(t *testing.T) {
	pool, db, _ := managed(t)
	_ = pool.AddConnection(alice, config.Connection{Name: "kept", URI: "mongodb://a:1", ReadOnly: true})
	box, _ := secret.NewBox(bytes.Repeat([]byte{3}, 32))
	again := service.NewPool(nil, 10)
	t.Cleanup(func() { _ = again.Close(t.Context()) })
	if err := again.UseStore(db, box); err != nil {
		t.Fatal(err)
	}
	views := again.VisibleConnections(alice)
	if len(views) != 1 || views[0].Name != "kept" || views[0].URI != "mongodb://a:1" || !views[0].ReadOnly {
		t.Errorf("after restart = %+v", views)
	}
	wrong, _ := secret.NewBox(bytes.Repeat([]byte{9}, 32))
	other := service.NewPool(nil, 10)
	t.Cleanup(func() { _ = other.Close(t.Context()) })
	if err := other.UseStore(db, wrong); err != nil || len(other.VisibleConnections(alice)) != 0 {
		t.Errorf("wrong key must skip the record, not fail: %v", err)
	}
}

func TestImportLegacyConnectionsOnce(t *testing.T) {
	pool, _, dir := managed(t)
	legacy := filepath.Join(dir, "connections.json")
	if err := os.WriteFile(legacy, []byte(`[{"name":"old","uri":"mongodb://old:1","read_only":true,"agent":"write"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := pool.ImportLegacy(legacy, "root"); err != nil || n != 1 {
		t.Fatalf("import = %d, %v", n, err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Error("legacy file not renamed")
	}
	if _, err := os.Stat(legacy + ".migrated"); err != nil {
		t.Error(err)
	}
	views := pool.VisibleConnections(bob)
	if got := strings.Join(names(views), ","); got != "default,old" {
		t.Errorf("bob sees %s (imported connections are shared)", got)
	}
	if sources := pool.Agent(root).Sources(); len(sources) != 0 {
		t.Errorf("the file opened a source to agents: %v", sources)
	}
	if n, err := pool.ImportLegacy(legacy, "root"); err != nil || n != 0 {
		t.Errorf("second import = %d, %v", n, err)
	}
}

func TestWithoutStoreConnectionsCannotBeSaved(t *testing.T) {
	pool := service.NewPool(nil, 10)
	t.Cleanup(func() { _ = pool.Close(t.Context()) })
	if err := pool.AddConnection(alice, config.Connection{Name: "a", URI: "mongodb://a:1"}); !errors.Is(err, service.ErrNoStore) {
		t.Errorf("err = %v", err)
	}
	if len(pool.VisibleConnections(alice)) != 0 {
		t.Error("connection added although it could not be saved")
	}
}

func TestSQLiteConnectionLifecycle(t *testing.T) {
	pool, _, _ := managed(t)
	sqlite := config.Connection{Kind: config.KindSQLite, Name: "lite", URI: "app.db"}
	if err := pool.AddConnection(alice, sqlite); !errors.Is(err, service.ErrBadConnection) {
		t.Fatalf("without SQLite directory: %v", err)
	}
	files := t.TempDir()
	pool.SetSQLiteDir(files)
	if err := pool.AddConnection(alice, sqlite); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "lite")
	if pool.ConnectionKind(id) != config.KindSQLite {
		t.Fatalf("kind = %q", pool.ConnectionKind(id))
	}
	// The file does not exist yet: opening must fail and must not create it.
	if err := pool.Ping(t.Context(), id); err == nil {
		t.Fatal("ping of a missing file succeeded")
	}
	if _, err := os.Stat(filepath.Join(files, "app.db")); err == nil {
		t.Fatal("ping created the file")
	}
	if err := os.WriteFile(filepath.Join(files, "app.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pool.Ping(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if tables, err := pool.SQLTables(t.Context(), id, "main"); err != nil || len(tables) != 0 {
		t.Fatalf("tables: %v, %v", tables, err)
	}
	// Document operations on a SQL connection are refused.
	if _, err := pool.Databases(t.Context(), id); !errors.Is(err, service.ErrWrongKind) {
		t.Fatalf("Databases on SQL connection: %v", err)
	}
}

func TestEnvConnectionIsMongoForSQLCalls(t *testing.T) {
	pool, _, _ := managed(t)
	if _, err := pool.SQLSchemas(t.Context(), "default"); !errors.Is(err, service.ErrWrongKind) {
		t.Fatalf("got %v", err)
	}
}

func TestPostgresConnectionRejectsRiskyOptions(t *testing.T) {
	pool, _, _ := managed(t)
	bad := config.Connection{Kind: config.KindPostgres, Name: "pg", URI: "postgres://u:p@h/db?sslrootcert=/etc/passwd"}
	if err := pool.AddConnection(alice, bad); !errors.Is(err, service.ErrBadConnection) {
		t.Fatalf("got %v", err)
	}
	good := config.Connection{Kind: config.KindPostgres, Name: "pg", URI: "postgres://u:p@h/db?sslmode=disable"}
	if err := pool.AddConnection(alice, good); err != nil {
		t.Fatal(err)
	}
}
