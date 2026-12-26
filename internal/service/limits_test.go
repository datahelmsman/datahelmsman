package service_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// The addresses below answer nothing: a refusal has to come before any dial.
func TestLimitsRefuseEveryWriteBeforeDialing(t *testing.T) {
	pool, _, _ := managed(t)
	ctx := t.Context()
	for _, c := range []config.Connection{
		{Kind: config.KindMongo, Name: "docs", URI: "mongodb://127.0.0.1:1"},
		{Kind: config.KindPostgres, Name: "tables", URI: "postgres://u:p@127.0.0.1:1/d"},
		{Kind: config.KindRedis, Name: "keys", URI: "redis://127.0.0.1:1"},
		{Kind: config.KindS3, Name: "files", URI: "s3://k:s@127.0.0.1:1?secure=false"},
	} {
		if err := pool.AddConnection(alice, c); err != nil {
			t.Fatal(err)
		}
	}
	mongo, pg := idOf(t, pool, alice, "docs"), idOf(t, pool, alice, "tables")
	keys, files := idOf(t, pool, alice, "keys"), idOf(t, pool, alice, "files")

	removals := map[string]func() error{
		"DropDatabase":    func() error { return pool.DropDatabase(ctx, mongo, "d") },
		"DropCollection":  func() error { return pool.DropCollection(ctx, mongo, "d", "c") },
		"DeleteMatching":  func() error { _, err := pool.DeleteMatching(ctx, mongo, "d", "c", "{a:1}"); return err },
		"DropIndex":       func() error { return pool.DropIndex(ctx, mongo, "d", "c", "i") },
		"DeleteDocument":  func() error { return pool.DeleteDocument(ctx, mongo, "d", "c", "1") },
		"GridFSDelete":    func() error { return pool.GridFSDelete(ctx, mongo, "d", "fs", "1") },
		"DropBucket":      func() error { return pool.DropBucket(ctx, mongo, "d", "fs") },
		"SQLDelete":       func() error { return pool.SQLDelete(ctx, pg, "s", "t", nil) },
		"SQLDropTable":    func() error { return pool.SQLDropTable(ctx, pg, "s", "t") },
		"SQLDropDatabase": func() error { return pool.SQLDropDatabase(ctx, pg, "d") },
		"SQLApplyChanges": func() error {
			return pool.SQLApplyChanges(ctx, pg, "s", "t", []sqldb.RowChange{{Delete: true}})
		},
		"KVDelete":       func() error { return pool.KVDelete(ctx, keys, "k") },
		"KVDeletePrefix": func() error { _, err := pool.KVDeletePrefix(ctx, keys, "k:"); return err },
		"KVHashDelete":   func() error { return pool.KVHashDelete(ctx, keys, "k", "f") },
		"StorageRemove":  func() error { return pool.StorageRemove(ctx, files, "b/f") },
	}
	writes := map[string]func() error{
		"CreateDatabase":   func() error { return pool.CreateDatabase(ctx, mongo, "d", "c") },
		"CreateCollection": func() error { return pool.CreateCollection(ctx, mongo, "d", "c") },
		"RenameCollection": func() error { return pool.RenameCollection(ctx, mongo, "d", "a", "b") },
		"CreateIndex":      func() error { _, err := pool.CreateIndex(ctx, mongo, "d", "c", "{a:1}"); return err },
		"AddDocument":      func() error { return pool.AddDocument(ctx, mongo, "d", "c", "{a:1}") },
		"UpdateDocument": func() error {
			return pool.UpdateDocument(ctx, mongo, "d", "c", "1", "{a:1}", service.FormatShell, "rev")
		},
		"Import": func() error { _, err := pool.Import(ctx, mongo, "d", "c", []byte(`{"a":1}`)); return err },
		"GridFSUpload": func() error {
			return pool.GridFSUpload(ctx, mongo, "d", "fs", "f", "text/plain", strings.NewReader("x"))
		},
		"CreateBucket": func() error { return pool.CreateBucket(ctx, mongo, "d", "fs") },
		"StartCopy": func() error {
			_, err := pool.StartCopy(ctx, service.CopyRequest{SourceConn: mongo, SourceDB: "a", DestConn: mongo, DestDB: "b"})
			return err
		},
		"KVSetString": func() error { return pool.KVSetString(ctx, keys, "k", "v", false) },
		"KVHashSet":   func() error { return pool.KVHashSet(ctx, keys, "k", "f", "v") },
		"KVSetTTL":    func() error { return pool.KVSetTTL(ctx, keys, "k", 0) },
		"StoragePut": func() error {
			return pool.StoragePut(ctx, files, "b", "f", strings.NewReader("x"), 1, false)
		},
		"StorageMkdir":  func() error { return pool.StorageMkdir(ctx, files, "b", "d") },
		"StorageRename": func() error { return pool.StorageRename(ctx, files, "b/f", "g") },
	}

	pool.SetLimits(false, true)
	for name, call := range removals {
		if err := call(); !errors.Is(err, service.ErrNoDelete) {
			t.Errorf("no-delete %s: %v", name, err)
		}
	}
	pool.SetLimits(true, false)
	for _, calls := range []map[string]func() error{removals, writes} {
		for name, call := range calls {
			if err := call(); !errors.Is(err, service.ErrReadOnlyConnection) {
				t.Errorf("read-only %s: %v", name, err)
			}
		}
	}
}

func TestLimitsReachSQL(t *testing.T) {
	pool, _, _ := managed(t)
	ctx := t.Context()
	pool.SetSQLiteDir(t.TempDir())
	if err := pool.CreateSQLiteDatabase(alice, config.Connection{Name: "file", URI: "a.db", Kind: config.KindSQLite}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "file")
	spec := sqldb.TableSpec{Schema: "main", Name: "t", Columns: []sqldb.ColumnSpec{{Name: "a", Type: "text"}}}
	if _, err := pool.SQLCreateTable(ctx, id, spec); err != nil {
		t.Fatal(err)
	}

	// The handle is open already; the mode has to apply to it all the same.
	pool.SetLimits(true, false)
	spec.Name = "u"
	if _, err := pool.SQLCreateTable(ctx, id, spec); !errors.Is(err, sqldb.ErrReadOnly) {
		t.Errorf("create table: %v", err)
	}
	if _, err := pool.SQLConsole(ctx, id, sqldb.ConsoleRequest{SQL: "INSERT INTO t VALUES ('x')"}); !errors.Is(err, sqldb.ErrForbidden) {
		t.Errorf("console write: %v", err)
	}

	pool.SetLimits(false, true)
	if _, err := pool.SQLConsole(ctx, id, sqldb.ConsoleRequest{SQL: "DELETE FROM t WHERE a = 'x'"}); !errors.Is(err, sqldb.ErrForbidden) {
		t.Errorf("console delete: %v", err)
	}
	if err := pool.DeleteSQLiteDatabase(alice, id); !errors.Is(err, service.ErrNoDelete) {
		t.Errorf("delete file: %v", err)
	}
}

func TestLimitsReachTheKeyAndCouchbaseConsoles(t *testing.T) {
	server := miniredis.RunT(t)
	// Couchbase refuses writes itself when the request asks for read-only.
	var askedReadOnly atomic.Bool
	couchbase := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ReadOnly bool `json:"readonly"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		askedReadOnly.Store(body.ReadOnly)
		_, _ = w.Write([]byte(`{"status":"success","results":[]}`))
	}))
	t.Cleanup(couchbase.Close)

	pool, _, _ := managed(t)
	ctx := t.Context()
	for _, c := range []config.Connection{
		{Kind: config.KindRedis, Name: "keys", URI: "redis://" + server.Addr()},
		{Kind: config.KindCouchbase, Name: "cb", URI: "couchbase://" + strings.TrimPrefix(couchbase.URL, "http://")},
	} {
		if err := pool.AddConnection(alice, c); err != nil {
			t.Fatal(err)
		}
	}
	keys, cb := idOf(t, pool, alice, "keys"), idOf(t, pool, alice, "cb")
	for _, mode := range []struct{ readOnly, noDelete bool }{{true, false}, {false, true}} {
		pool.SetLimits(mode.readOnly, mode.noDelete)
		if _, err := pool.KVExec(ctx, keys, "DEL a"); !errors.Is(err, service.ErrBadName) {
			t.Errorf("%+v redis: %v", mode, err)
		}
		askedReadOnly.Store(false)
		_, err := pool.CBExec(ctx, cb, "DELETE FROM a")
		switch {
		case mode.readOnly && !askedReadOnly.Load():
			t.Errorf("%+v couchbase: server not asked for read-only", mode)
		case mode.noDelete && err == nil:
			t.Errorf("%+v couchbase: delete accepted", mode)
		}
	}
}
