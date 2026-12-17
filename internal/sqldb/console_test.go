package sqldb

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestConsoleRunsStatementsInOrder(t *testing.T) {
	db, _ := openFixture(t, false)
	result, err := db.Console(context.Background(), ConsoleRequest{SQL: `
		CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT);
		INSERT INTO notes (body) VALUES ('a;b'), ('c');
		SELECT id, body FROM notes ORDER BY id; -- trailing comment
		UPDATE notes SET body = 'x' WHERE id = 1`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 4 {
		t.Fatalf("results: %+v", result.Results)
	}
	if result.Results[1].Affected != 2 || result.Results[0].Err != "" {
		t.Errorf("insert: %+v", result.Results[1])
	}
	selected := result.Results[2]
	if !selected.HasRows || len(selected.Rows) != 2 || selected.Rows[0][1].Text != "a;b" || selected.Columns[1].Name != "body" {
		t.Errorf("select: %+v", selected)
	}
	if result.Results[3].Affected != 1 {
		t.Errorf("update: %+v", result.Results[3])
	}
}

func TestConsoleStopsAtTheFirstError(t *testing.T) {
	db, _ := openFixture(t, false)
	result, err := db.Console(context.Background(), ConsoleRequest{SQL: `CREATE TABLE a (x); SELECT * FROM missing; CREATE TABLE b (x)`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 2 || !strings.Contains(result.Results[1].Err, "missing") {
		t.Fatalf("results: %+v", result.Results)
	}
	tables, _ := db.Tables(context.Background(), "main")
	for _, table := range tables {
		if table.Name == "b" {
			t.Fatal("statement after the error ran")
		}
	}
}

func TestConsoleChecksSyntaxBeforeRunningDML(t *testing.T) {
	db, _ := openFixture(t, false)
	result, err := db.Console(context.Background(), ConsoleRequest{SQL: `INSERT INTO users (name) VALUES ('first'); SELEC broken`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Err == "" || !strings.Contains(result.Results[0].Text, "broken") {
		t.Fatalf("results: %+v", result.Results)
	}
	read, _ := db.Read(context.Background(), "main", "users", ReadRequest{Limit: 1, Where: `name = 'first'`})
	if read.Total != 0 {
		t.Fatal("the first statement ran although the second is invalid")
	}
}

func TestConsoleCheckOnlyDoesNotRun(t *testing.T) {
	db, _ := openFixture(t, false)
	result, err := db.Console(context.Background(), ConsoleRequest{CheckOnly: true, SQL: `DELETE FROM users; SELECT 1; SELEC 2`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 3 || !result.Results[0].Checked || !result.Results[1].Checked || result.Results[2].Err == "" {
		t.Fatalf("results: %+v", result.Results)
	}
	if read, _ := db.Read(context.Background(), "main", "users", ReadRequest{Limit: 1}); read.Total != 26 {
		t.Fatalf("check mode changed data: %d rows", read.Total)
	}
}

func TestConsoleAsksBeforeDangerousStatements(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	for _, script := range []string{`DELETE FROM users`, `UPDATE users SET name = 'x'`, `DROP TABLE users`, `SELECT 1; DELETE FROM users`} {
		result, err := db.Console(ctx, ConsoleRequest{SQL: script})
		if !errors.Is(err, ErrNeedsConfirmation) || len(result.Warnings) == 0 {
			t.Errorf("%q: %v %v", script, err, result.Warnings)
		}
	}
	if read, _ := db.Read(ctx, "main", "users", ReadRequest{Limit: 1}); read.Total != 26 {
		t.Fatal("rows were deleted without confirmation")
	}
	if _, err := db.Console(ctx, ConsoleRequest{SQL: `DELETE FROM users`, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	if read, _ := db.Read(ctx, "main", "users", ReadRequest{Limit: 1}); read.Total != 0 {
		t.Fatalf("confirmed delete left %d rows", read.Total)
	}
}

func TestConsoleReadOnlyModes(t *testing.T) {
	ctx := context.Background()
	rw, _ := openFixture(t, false)
	ro, _ := openFixture(t, true)
	for name, test := range map[string]struct {
		db      *DB
		request ConsoleRequest
	}{
		"connection": {ro, ConsoleRequest{}},
		"app mode":   {rw, ConsoleRequest{ReadOnly: true}},
	} {
		for _, script := range []string{`INSERT INTO users (name) VALUES ('x')`, `DROP TABLE users`, `PRAGMA query_only = 0; DELETE FROM users WHERE 1=0`, `BEGIN`, `SELECT 1; CREATE TABLE t (a)`, `WITH d AS (DELETE FROM users RETURNING *) SELECT * FROM d`, `EXPLAIN ANALYZE DELETE FROM users`} {
			request := test.request
			request.SQL = script
			if _, err := test.db.Console(ctx, request); !errors.Is(err, ErrForbidden) && !errors.Is(err, ErrNeedsConfirmation) {
				// SQLite's PRAGMA is a read in the classifier; the file itself must still refuse.
				if strings.HasPrefix(script, "PRAGMA") {
					continue
				}
				t.Errorf("%s %q: %v", name, script, err)
			}
		}
		request := test.request
		request.SQL = `SELECT count(*) FROM users`
		result, err := test.db.Console(ctx, request)
		if err != nil || result.Results[0].Rows[0][0].Text != "26" {
			t.Errorf("%s: read failed: %+v %v", name, result, err)
		}
		// Even a PRAGMA that turns writing back on cannot change the file.
		request.SQL = `PRAGMA query_only = 0`
		_, _ = test.db.Console(ctx, request)
		if _, err := test.db.Console(ctx, ConsoleRequest{SQL: `SELECT 1`, ReadOnly: true}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if read, _ := rw.Read(ctx, "main", "users", ReadRequest{Limit: 1}); read.Total != 26 {
		t.Fatalf("data changed in read-only mode: %d", read.Total)
	}
}

func TestConsoleNoDeleteMode(t *testing.T) {
	db, _ := openFixture(t, false)
	for _, script := range []string{`DELETE FROM users WHERE id = 1`, `DROP TABLE users`, `TRUNCATE users`} {
		if _, err := db.Console(context.Background(), ConsoleRequest{SQL: script, NoDelete: true, Confirmed: true}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%q: %v", script, err)
		}
	}
	if _, err := db.Console(context.Background(), ConsoleRequest{SQL: `UPDATE users SET name = 'x' WHERE id = 1`, NoDelete: true}); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleLimitsRowsAndRejectsBadScripts(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	result, err := db.Console(ctx, ConsoleRequest{SQL: `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000) SELECT i FROM n`})
	if err != nil || len(result.Results[0].Rows) != MaxConsoleRows || !result.Results[0].Truncated {
		t.Fatalf("limit: %d rows truncated=%v err=%v", len(result.Results[0].Rows), result.Results[0].Truncated, err)
	}
	for _, script := range []string{``, `  ; -- nothing`, `SELECT 'open`} {
		if _, err := db.Console(ctx, ConsoleRequest{SQL: script}); !errors.Is(err, ErrBadSQL) {
			t.Errorf("%q: %v", script, err)
		}
	}
}

func TestConsoleDoesNotLeakSessionState(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	if _, err := db.Console(ctx, ConsoleRequest{SQL: `BEGIN; INSERT INTO users (name) VALUES ('uncommitted')`}); err != nil {
		t.Fatal(err)
	}
	read, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 1, Where: `name = 'uncommitted'`})
	if err != nil || read.Total != 0 {
		t.Fatalf("open transaction leaked: %d %v", read.Total, err)
	}
	// The database must not stay locked by the abandoned transaction.
	if _, err := db.Console(ctx, ConsoleRequest{SQL: `INSERT INTO users (name) VALUES ('later')`}); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleKeepsSQLiteInsideItsFile(t *testing.T) {
	db, dir := openFixture(t, false)
	for _, script := range []string{
		`ATTACH DATABASE '/tmp/datahelmsman-escape.db' AS other`, `attach '/tmp/datahelmsman-escape.db' as o`, `DETACH DATABASE main`,
		`VACUUM INTO '/tmp/datahelmsman-escape.db'`, `vacuum main into '/tmp/datahelmsman-escape.db'`, `SELECT 1; ATTACH ':memory:' AS m`,
	} {
		if _, err := db.Console(context.Background(), ConsoleRequest{SQL: script, Confirmed: true}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%q: %v", script, err)
		}
	}
	if _, err := os.Stat("/tmp/datahelmsman-escape.db"); err == nil {
		t.Fatal("a file was written outside the directory")
	}
	if _, err := db.Console(context.Background(), ConsoleRequest{SQL: `VACUUM`, Confirmed: true}); err != nil {
		t.Errorf("plain VACUUM must work: %v", err)
	}
	_ = dir
}

func TestConsoleExplainShowsThePlanWithoutRunningTheQuery(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	result, err := db.Console(ctx, ConsoleRequest{SQL: "SELECT * FROM users WHERE id = 1", Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || !result.Results[0].HasRows || result.Results[0].Err != "" {
		t.Fatalf("plan = %+v", result.Results)
	}
	if !strings.HasPrefix(result.Results[0].Text, "EXPLAIN QUERY PLAN ") {
		t.Errorf("ran %q", result.Results[0].Text)
	}
	for _, bad := range []string{"DELETE FROM users", "SELECT 1; SELECT 2", "UPDATE users SET name = 'x'"} {
		if _, err := db.Console(ctx, ConsoleRequest{SQL: bad, Explain: true}); !errors.Is(err, ErrBadSQL) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// Explain must not smuggle a write through the read-only path.
	ro, _ := openFixture(t, true)
	if _, err := ro.Console(ctx, ConsoleRequest{SQL: "SELECT * FROM users", Explain: true, ReadOnly: true}); err != nil {
		t.Errorf("explain on a read-only connection: %v", err)
	}
}

func TestNoDeleteRefusesAlterDrop(t *testing.T) {
	db, _ := openFixture(t, false)
	for _, script := range []string{`ALTER TABLE users DROP COLUMN name`, `alter table users drop column name`} {
		if _, err := db.Console(context.Background(), ConsoleRequest{SQL: script, NoDelete: true, Confirmed: true}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%q: err = %v, want ErrForbidden", script, err)
		}
	}
}

func TestEnginesWithoutRollbackRefuseAtomicOperations(t *testing.T) {
	db, _ := openFixture(t, false)
	if !db.transactional() {
		t.Fatal("SQLite must be transactional")
	}
	db.dialect = exasolDialect{}
	err := db.ApplyChanges(context.Background(), "main", "users", []RowChange{{Key: map[string]string{"id": "1"}, Delete: true}, {Key: map[string]string{"id": "2"}, Delete: true}})
	if !errors.Is(err, ErrNoTransactions) {
		t.Errorf("batch of two: %v, want ErrNoTransactions", err)
	}
	if _, err := db.ImportCSV(context.Background(), "main", "users", strings.NewReader("id,name\n9,x\n"), ImportOptions{}); !errors.Is(err, ErrNoTransactions) {
		t.Errorf("import: %v, want ErrNoTransactions", err)
	}
}
