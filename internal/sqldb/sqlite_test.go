package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newSQLiteFile(t *testing.T, dir, name string) {
	t.Helper()
	handle, err := sql.Open("sqlite", "file:"+filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	for _, stmt := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE VIEW user_names AS SELECT name FROM users`,
	} {
		if _, err := handle.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolveSQLitePathRejectsEscapes(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.db"), filepath.Join(dir, "file-link.db")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "..", "../x.db", "a/../../x.db", "/etc/passwd", "link/secret.db", "file-link.db", "link/new.db"} {
		if _, err := ResolveSQLitePath(dir, name); err == nil {
			t.Errorf("%q: want an error", name)
		}
	}
	if _, err := ResolveSQLitePath("", "x.db"); !errors.Is(err, ErrSQLiteDisabled) {
		t.Errorf("empty dir: got %v", err)
	}
	if got, err := ResolveSQLitePath(dir, "ok.db"); err != nil || filepath.Dir(got) == "" {
		t.Errorf("plain name: %q, %v", got, err)
	}
}

func TestSQLiteListsTablesAndViews(t *testing.T) {
	dir := t.TempDir()
	newSQLiteFile(t, dir, "app.db")
	db, err := Open(context.Background(), "sqlite", "app.db", Options{SQLiteDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	schemas, err := db.Schemas(context.Background())
	if err != nil || len(schemas) != 1 || schemas[0] != "main" {
		t.Fatalf("schemas: %v, %v", schemas, err)
	}
	tables, err := db.Tables(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 2 || tables[0].Name != "user_names" || !tables[0].View || tables[1].Name != "users" || tables[1].View {
		t.Fatalf("tables: %+v", tables)
	}
}

func TestSQLiteMissingFileIsNotCreated(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(context.Background(), "sqlite", "missing.db", Options{SQLiteDir: dir}); err == nil {
		t.Fatal("want an error for a missing file")
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); err == nil {
		t.Fatal("file was created")
	}
}

func TestSQLiteReadOnlyRefusesWrites(t *testing.T) {
	dir := t.TempDir()
	newSQLiteFile(t, dir, "app.db")
	db, err := Open(context.Background(), "sqlite", "app.db", Options{SQLiteDir: dir, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.sql.Exec(`INSERT INTO users (name) VALUES ('x')`); err == nil {
		t.Fatal("write on a read-only connection succeeded")
	}
}

func TestQuoteIdent(t *testing.T) {
	if got := (sqliteDialect{}).QuoteIdent(`a"b`); got != `"a""b"` {
		t.Fatalf("got %s", got)
	}
}

func TestResolveSQLitePathAnyDirAcceptsOnlyAbsolutePaths(t *testing.T) {
	file := filepath.Join(t.TempDir(), "any.db")
	got, err := ResolveSQLitePath(AnyDir, file)
	if err != nil || got != file {
		t.Errorf("ResolveSQLitePath(AnyDir, %q) = %q, %v", file, got, err)
	}
	if _, err := ResolveSQLitePath(AnyDir, "relative.db"); !errors.Is(err, ErrPathEscapes) {
		t.Errorf("relative path = %v, want ErrPathEscapes", err)
	}
	// A fixed directory still refuses absolute paths.
	if _, err := ResolveSQLitePath(t.TempDir(), file); !errors.Is(err, ErrPathEscapes) {
		t.Errorf("absolute path inside a confined directory = %v, want ErrPathEscapes", err)
	}
}
