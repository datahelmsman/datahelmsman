package sqldb

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

var volatileHeader = regexp.MustCompile(`(?m)^-- (Engine|Source):.*\n`)

func dumpToString(t *testing.T, db *DB, request DumpRequest) string {
	t.Helper()
	var out bytes.Buffer
	if err := db.Dump(context.Background(), &out, request); err != nil {
		t.Fatalf("dump: %v\n%s", err, out.String())
	}
	return out.String()
}

// restoreScript runs a dump on a plain connection, statement by statement.
func restoreScript(t *testing.T, handle *sql.DB, script string, opts sqlcheck.Options) {
	t.Helper()
	statements, err := sqlcheck.Split(script, opts)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := handle.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, statement := range statements {
		if _, err := conn.ExecContext(context.Background(), statement.Text); err != nil {
			t.Fatalf("restore failed at %q: %v", statement.Text, err)
		}
	}
}

func TestSQLiteDumpRoundTrip(t *testing.T) {
	db, dir := openFixture(t, false)
	ctx := context.Background()
	for _, stmt := range []string{
		`CREATE TABLE odd (id INTEGER PRIMARY KEY AUTOINCREMENT, f REAL, t TEXT, b BLOB, n NUMERIC, d DATETIME)`,
		`INSERT INTO odd (f, t, b, n, d) VALUES (0.30000000000000004, 'it''s a "test"; -- not a comment' || char(10) || 'line two', x'00ff7f', 12.50, '2026-01-02 03:04:05')`,
		`INSERT INTO odd (f, t, b, n, d) VALUES (NULL, '', x'', NULL, NULL)`,
		`INSERT INTO odd (f, t) VALUES (1e300, 'ünïcödé 日本語 🚀')`,
		`CREATE INDEX odd_t ON odd (t)`,
		`CREATE TRIGGER odd_log AFTER INSERT ON odd BEGIN UPDATE users SET score = score + 1 WHERE id = 1; END`,
		`INSERT INTO posts (user_id, body) VALUES (1, 'hello'), (2, 'world')`,
		`DELETE FROM odd WHERE id = 2`,
	} {
		if _, err := db.sql.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	script := dumpToString(t, db, DumpRequest{Name: "fixture"})
	for _, want := range []string{"PRAGMA foreign_keys = OFF;", `CREATE TABLE users`, `INSERT INTO "users"`, `CREATE VIEW names`, "CREATE INDEX odd_t", "CREATE TRIGGER odd_log", "sqlite_sequence", "X'00FF7F'"} {
		if !strings.Contains(script, want) {
			t.Errorf("dump lacks %q", want)
		}
	}

	// Restore into a fresh database and dump again: the scripts must match.
	target := filepath.Join(dir, "restored.db")
	handle, err := sql.Open("sqlite", "file:"+target)
	if err != nil {
		t.Fatal(err)
	}
	restoreScript(t, handle, script, sqlcheck.Options{})
	_ = handle.Close()
	restored, err := Open(ctx, "sqlite", "restored.db", Options{SQLiteDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	again := dumpToString(t, restored, DumpRequest{Name: "fixture"})
	if volatileHeader.ReplaceAllString(script, "") != volatileHeader.ReplaceAllString(again, "") {
		t.Fatalf("round trip differs:\n--- original\n%s\n--- restored\n%s", script, again)
	}
	row, err := restored.Read(ctx, "main", "odd", ReadRequest{Limit: 5, Sort: []SortKey{{Column: "id"}}})
	if err != nil || len(row.Rows) != 2 || row.Rows[0][1].Text != "0.30000000000000004" || !strings.Contains(row.Rows[0][2].Text, "\nline two") {
		t.Fatalf("restored data: %+v %v", row.Rows, err)
	}
	// The AUTOINCREMENT counter survived (id 2 was deleted, the next one is 4).
	if err := restored.Insert(ctx, "main", "odd", map[string]FieldValue{"id": {Default: true}, "t": {Text: "next"}}); err != nil {
		t.Fatal(err)
	}
	if next, _ := restored.Read(ctx, "main", "odd", ReadRequest{Limit: 1, Where: `t = 'next'`}); next.Rows[0][0].Text != "4" {
		t.Errorf("autoincrement counter lost: %v", next.Rows)
	}
}

func TestSQLiteDumpModesAndSelection(t *testing.T) {
	db, _ := openFixture(t, false)
	schemaOnly := dumpToString(t, db, DumpRequest{SchemaOnly: true})
	if strings.Contains(schemaOnly, "INSERT INTO") || !strings.Contains(schemaOnly, "CREATE TABLE users") {
		t.Errorf("schema only:\n%s", schemaOnly)
	}
	dataOnly := dumpToString(t, db, DumpRequest{DataOnly: true})
	if strings.Contains(dataOnly, "CREATE TABLE") || !strings.Contains(dataOnly, "INSERT INTO") {
		t.Errorf("data only:\n%s", dataOnly)
	}
	one := dumpToString(t, db, DumpRequest{Schema: "main", Table: "posts"})
	if strings.Contains(one, "CREATE TABLE users") || !strings.Contains(one, "CREATE TABLE posts") {
		t.Errorf("single table:\n%s", one)
	}
	// 26 users with a batch size of 500 stay in one statement; a bigger table splits.
	if _, err := db.sql.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1200) INSERT INTO posts (user_id, body) SELECT 1, 'p' || i FROM n`); err != nil {
		t.Fatal(err)
	}
	big := dumpToString(t, db, DumpRequest{Schema: "main", Table: "posts", DataOnly: true})
	if got := strings.Count(big, "INSERT INTO"); got != 3 {
		t.Errorf("1200 rows should need 3 statements, got %d", got)
	}
	for _, request := range []DumpRequest{{Schema: "nope"}, {Schema: "main", Table: "nope"}} {
		var out bytes.Buffer
		if err := db.Dump(context.Background(), &out, request); !errors.Is(err, ErrNotFound) {
			t.Errorf("%+v: %v", request, err)
		}
	}
}

func TestDumpStopsOnWriteError(t *testing.T) {
	db, _ := openFixture(t, false)
	if err := db.Dump(context.Background(), failingWriter{}, DumpRequest{}); err == nil {
		t.Fatal("write error ignored")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestDumpOfReadOnlyConnection(t *testing.T) {
	db, _ := openFixture(t, true)
	if script := dumpToString(t, db, DumpRequest{}); !strings.Contains(script, "CREATE TABLE users") {
		t.Fatalf("read-only dump:\n%s", script)
	}
}
