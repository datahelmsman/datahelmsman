package service_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

func TestSQLiteDatabaseCreateAndDelete(t *testing.T) {
	pool, _, _ := managed(t)
	files := t.TempDir()
	pool.SetSQLiteDir(files)
	made := config.Connection{Name: "made", URI: "made.db"}
	if err := pool.CreateSQLiteDatabase(alice, made); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(files, "made.db")); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "made")
	if err := pool.Ping(t.Context(), id); err != nil {
		t.Fatalf("new database does not open: %v", err)
	}
	// A second connection to the same file may not be created over it.
	if err := pool.CreateSQLiteDatabase(alice, config.Connection{Name: "again", URI: "made.db"}); !errors.Is(err, service.ErrAlreadyExists) {
		t.Fatalf("existing file: %v", err)
	}
	if err := pool.CreateSQLiteDatabase(alice, config.Connection{Name: "bad", URI: "../outside.db"}); !errors.Is(err, service.ErrBadConnection) {
		t.Fatalf("escape: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(files), "outside.db")); err == nil {
		t.Fatal("file created outside the directory")
	}
	// A failed save does not leave a file behind.
	if err := pool.CreateSQLiteDatabase(alice, config.Connection{Name: "made", URI: "second.db"}); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := os.Stat(filepath.Join(files, "second.db")); err == nil {
		t.Fatal("orphan file left behind")
	}

	// Sharing the file blocks deletion; strangers cannot delete; the owner can.
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindSQLite, Name: "alias", URI: "made.db"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.DeleteSQLiteDatabase(alice, id); !errors.Is(err, service.ErrAlreadyExists) {
		t.Fatalf("file in use by another connection: %v", err)
	}
	if err := pool.RemoveConnection(alice, idOf(t, pool, alice, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := pool.DeleteSQLiteDatabase(bob, id); err == nil {
		t.Fatal("stranger deleted a private database")
	}
	// Like removing a connection, admins may delete a user's database file.
	if err := pool.DeleteSQLiteDatabase(root, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(files, "made.db")); err == nil {
		t.Fatal("file still exists")
	}
}

func TestDeleteSQLiteDatabaseByOwner(t *testing.T) {
	pool, _, _ := managed(t)
	files := t.TempDir()
	pool.SetSQLiteDir(files)
	if err := pool.CreateSQLiteDatabase(alice, config.Connection{Name: "mine", URI: "mine.db"}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "mine")
	if err := pool.DeleteSQLiteDatabase(alice, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(files, "mine.db")); err == nil {
		t.Fatal("file still exists")
	}
	if pool.CanUse(alice, id) {
		t.Fatal("connection still exists")
	}
	if err := pool.DeleteSQLiteDatabase(alice, "default"); err == nil {
		t.Fatal("deleted the environment connection")
	}
}

func TestDerivedConnectionKeepsCredentialsAndChangesDatabase(t *testing.T) {
	pool, _, _ := managed(t)
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindPostgres, Name: "pg", URI: "postgres://u:pw@h:5432/one?sslmode=disable", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "pg")
	if err := pool.AddDerivedConnection(alice, id, "two"); err != nil {
		t.Fatal(err)
	}
	derived := idOf(t, pool, alice, "pg - two")
	for _, view := range pool.VisibleConnections(alice) {
		if view.ID == derived && (view.URI != "postgres://u:pw@h:5432/two?sslmode=disable" || !view.ReadOnly || view.Shared) {
			t.Fatalf("derived: %+v", view.Connection)
		}
	}
	// SQL Server names the database in a query option; the path is an instance.
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindMSSQL, Name: "ms", URI: "sqlserver://u:pw@h:1433/INST?database=one&encrypt=disable"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.AddDerivedConnection(alice, idOf(t, pool, alice, "ms"), "two"); err != nil {
		t.Fatal(err)
	}
	msDerived := idOf(t, pool, alice, "ms - two")
	for _, view := range pool.VisibleConnections(alice) {
		if view.ID == msDerived && view.URI != "sqlserver://u:pw@h:1433/INST?database=two&encrypt=disable" {
			t.Fatalf("derived sqlserver: %s", view.URI)
		}
	}
	if err := pool.AddDerivedConnection(bob, id, "x"); !errors.Is(err, service.ErrUnknownConnection) {
		t.Fatalf("stranger: %v", err)
	}
	if err := pool.AddDerivedConnection(alice, "default", "x"); !errors.Is(err, service.ErrBadConnection) {
		t.Fatalf("mongo source: %v", err)
	}
	if err := pool.AddDerivedConnection(alice, id, "x\n"); !errors.Is(err, service.ErrBadConnection) {
		t.Fatalf("bad name: %v", err)
	}
}
