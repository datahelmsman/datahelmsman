package service_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

func text(s string) *string { return &s }

// agentPool has a local folder "files" and a SQLite file "db" of alice, both
// still closed to agents.
func agentPool(t *testing.T) (pool *service.Pool, db *store.Store, folder, files, sql string) {
	t.Helper()
	pool, db, _ = managed(t)
	pool.AllowLocalFiles(t.TempDir())
	pool.SetSQLiteDir(sqldb.AnyDir)
	folder = t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"a.txt": "one", "sub/b.txt": "two"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []config.Connection{
		{Kind: config.KindLocal, Name: "files", URI: folder, Shared: true},
		{Kind: config.KindSQLite, Name: "db", URI: file},
	} {
		if err := pool.AddConnection(alice, c); err != nil {
			t.Fatal(err)
		}
	}
	files, sql = idOf(t, pool, alice, "files"), idOf(t, pool, alice, "db")
	if _, err := pool.SQLConsole(t.Context(), sql, sqldb.ConsoleRequest{SQL: "CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)"}); err != nil {
		t.Fatal(err)
	}
	return pool, db, folder, files, sql
}

func allow(t *testing.T, pool *service.Pool, level string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if err := pool.SetAgentAccess(alice, id, level); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentSeesNothingUnlessAllowed(t *testing.T) {
	pool, db, _, files, sql := agentPool(t)
	agent := pool.Agent(alice)
	if sources := agent.Sources(); len(sources) != 0 {
		t.Fatalf("sources by default: %v", sources)
	}
	if _, err := agent.List(t.Context(), "files", nil); !errors.Is(err, service.ErrUnknownConnection) {
		t.Errorf("closed source: %v", err)
	}
	if err := pool.SetAgentAccess(bob, files, config.AgentWrite); !errors.Is(err, service.ErrNotAllowed) {
		t.Errorf("another user opened a source: %v", err)
	}
	if err := pool.SetAgentAccess(root, sql, config.AgentRead); !errors.Is(err, service.ErrUnknownConnection) {
		t.Errorf("admin opened a private source: %v", err)
	}
	if err := pool.SetAgentAccess(alice, files, "admin"); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("unknown level: %v", err)
	}
	allow(t, pool, config.AgentRead, files, sql)
	if sources := agent.Sources(); len(sources) != 2 || sources[0].Name != "db" || sources[0].Access != config.AgentRead {
		t.Fatalf("sources: %v", sources)
	}
	// Bob shares the shared folder's level, not alice's private database.
	if sources := pool.Agent(bob).Sources(); len(sources) != 1 || sources[0].ID != files {
		t.Errorf("bob: %v", sources)
	}
	// The level survives a restart.
	again := service.NewPool(nil, 10)
	t.Cleanup(func() { _ = again.Close(t.Context()) })
	if err := again.UseStore(db, managedBox(t)); err != nil {
		t.Fatal(err)
	}
	if sources := again.Agent(alice).Sources(); len(sources) != 2 {
		t.Errorf("after reload: %v", sources)
	}
}

func TestAgentReadOnly(t *testing.T) {
	pool, _, _, files, sql := agentPool(t)
	ctx := t.Context()
	allow(t, pool, config.AgentRead, files, sql)
	agent := pool.Agent(alice)
	data, err := agent.Read(ctx, service.AgentReadRequest{Source: "files", Path: []string{"a.txt"}})
	if err != nil || *data.Content != "one" {
		t.Fatalf("read: %v %v", data, err)
	}
	table := service.AgentWriteRequest{
		Source: "db", Path: []string{"main", "t"}, Values: map[string]*string{"name": text("x")},
		Key: map[string]string{"id": "1"}, Revision: "r",
	}
	file := service.AgentWriteRequest{Source: "files", Path: []string{"a.txt"}, Content: text("new"), Revision: data.Revision}
	for name, call := range map[string]error{
		"create row":  agent.Create(ctx, table),
		"change row":  agent.Change(ctx, table),
		"delete row":  agent.Delete(ctx, table),
		"create file": agent.Create(ctx, file),
		"change file": agent.Change(ctx, file),
		"delete file": agent.Delete(ctx, file),
	} {
		if !errors.Is(call, service.ErrAgentAccess) {
			t.Errorf("%s: %v", name, call)
		}
	}
	if _, err := agent.Copy(ctx, service.AgentCopyRequest{Source: "files", Path: []string{"a.txt"}, To: "files", ToPath: []string{"sub"}}); !errors.Is(err, service.ErrAgentAccess) {
		t.Errorf("copy: %v", err)
	}
}

func TestAgentFiles(t *testing.T) {
	pool, _, folder, files, _ := agentPool(t)
	ctx := t.Context()
	allow(t, pool, config.AgentWrite, files)
	agent := pool.Agent(alice)
	at := func(path ...string) service.AgentWriteRequest {
		return service.AgentWriteRequest{Source: "files", Path: path, Content: text("new")}
	}
	if err := agent.Create(ctx, at("a.txt")); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("create over a file: %v", err)
	}
	for _, path := range [][]string{{"sub"}, {""}, {}} {
		if err := agent.Delete(ctx, at(path...)); err == nil {
			t.Errorf("deleted folder %q", path)
		}
	}
	if _, err := os.Stat(filepath.Join(folder, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Read(ctx, service.AgentReadRequest{Source: "files", Path: []string{"..", "secret"}}); err == nil {
		t.Error("left the folder")
	}
	data, err := agent.Read(ctx, service.AgentReadRequest{Source: "files", Path: []string{"a.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	change := at("a.txt")
	if err := agent.Change(ctx, change); !errors.Is(err, service.ErrAgentRequest) {
		t.Errorf("without revision: %v", err)
	}
	change.Revision = data.Revision
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("by someone else"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agent.Change(ctx, change); !errors.Is(err, service.ErrConflict) {
		t.Errorf("stale revision: %v", err)
	}
	data, _ = agent.Read(ctx, service.AgentReadRequest{Source: "files", Path: []string{"a.txt"}})
	change.Revision = data.Revision
	pool.SetLimits(false, true)
	if err := agent.Change(ctx, change); !errors.Is(err, service.ErrNoDelete) {
		t.Errorf("replace under no-delete: %v", err)
	}
	if err := agent.Delete(ctx, at("a.txt")); !errors.Is(err, service.ErrNoDelete) {
		t.Errorf("delete under no-delete: %v", err)
	}
	pool.SetLimits(true, false)
	if err := agent.Create(ctx, at("c.txt")); !errors.Is(err, service.ErrReadOnlyConnection) {
		t.Errorf("read-only mode: %v", err)
	}
	if sources := agent.Sources(); sources[0].Access != config.AgentRead {
		t.Errorf("shown access: %v", sources)
	}
	pool.SetLimits(false, false)
	if err := agent.Change(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err := agent.Delete(ctx, at("a.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestAgentRows(t *testing.T) {
	pool, _, _, _, sql := agentPool(t)
	ctx := t.Context()
	allow(t, pool, config.AgentWrite, sql)
	agent := pool.Agent(alice)
	write := service.AgentWriteRequest{Source: "db", Path: []string{"main", "t"}}
	for _, name := range []string{"one", "two", "three"} {
		write.Values = map[string]*string{"name": text(name)}
		if err := agent.Create(ctx, write); err != nil {
			t.Fatal(err)
		}
	}
	page, err := agent.Read(ctx, service.AgentReadRequest{Source: "db", Path: []string{"main", "t"}, Limit: 2, Sort: "id"})
	if err != nil || len(page.Rows) != 2 || !page.More || page.Total != 3 || page.PrimaryKey[0] != "id" {
		t.Fatalf("page: %+v %v", page, err)
	}
	// Without a key there is nothing to delete: never a whole table.
	if err := agent.Delete(ctx, write); !errors.Is(err, service.ErrAgentForbidden) {
		t.Errorf("delete without key: %v", err)
	}
	write.Key = map[string]string{"id": "1"}
	row, err := agent.Read(ctx, service.AgentReadRequest{Source: "db", Path: write.Path, Key: write.Key})
	if err != nil || row.Revision == "" {
		t.Fatalf("row: %+v %v", row, err)
	}
	write.Values, write.Revision = map[string]*string{"name": nil}, row.Revision
	if err := agent.Change(ctx, write); err != nil {
		t.Fatal(err)
	}
	if err := agent.Change(ctx, write); err == nil {
		t.Error("changed with a stale revision")
	}
	if err := agent.Delete(ctx, write); err != nil {
		t.Fatal(err)
	}
	// A copy onto itself would replace the table.
	if _, err := agent.Copy(ctx, service.AgentCopyRequest{Source: "db", Path: []string{"main", "t"}, To: "db"}); err == nil {
		t.Error("copy replaced a table")
	}
}
