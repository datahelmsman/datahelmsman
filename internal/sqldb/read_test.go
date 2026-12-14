package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func openFixture(t *testing.T, readOnly bool) (*DB, string) {
	t.Helper()
	dir := t.TempDir()
	handle, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT, score REAL DEFAULT 1.5, data BLOB)`,
		`CREATE UNIQUE INDEX users_name ON users (name)`,
		`CREATE TABLE posts (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users (id), body TEXT)`,
		`CREATE TABLE "we""ird" (a, b)`,
		`CREATE VIEW names AS SELECT name FROM users`,
	}
	for i := 1; i <= 25; i++ {
		statements = append(statements, fmt.Sprintf(`INSERT INTO users (name, score) VALUES ('user%02d', %d)`, i, i))
	}
	statements = append(statements, `INSERT INTO users (name, data) VALUES (NULL, x'00ff')`, `INSERT INTO "we""ird" VALUES (1, 2)`)
	for _, stmt := range statements {
		if _, err := handle.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	_ = handle.Close()
	db, err := Open(context.Background(), "sqlite", "app.db", Options{SQLiteDir: dir, ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dir
}

func TestReadPagesAndSorts(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	result, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 10, Offset: 20, Sort: []SortKey{{Column: "id"}}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 26 || len(result.Rows) != 6 || result.Rows[0][0].Text != "21" {
		t.Fatalf("total=%d rows=%d first=%v", result.Total, len(result.Rows), result.Rows[0])
	}
	result, err = db.Read(ctx, "main", "users", ReadRequest{Limit: 3, Sort: []SortKey{{Column: "id", Desc: true}}})
	if err != nil || result.Rows[0][0].Text != "26" {
		t.Fatalf("desc: %v %v", result.Rows, err)
	}
	// An unknown sort column is ignored instead of reaching the SQL text.
	if _, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 3, Sort: []SortKey{{Column: `id; DROP TABLE users`}}}); err != nil {
		t.Fatal(err)
	}
}

func TestReadFormatsValues(t *testing.T) {
	db, _ := openFixture(t, false)
	result, err := db.Read(context.Background(), "main", "users", ReadRequest{Limit: 1, Offset: 25, Sort: []SortKey{{Column: "id"}}})
	if err != nil {
		t.Fatal(err)
	}
	row := result.Rows[0]
	if !row[1].Null || row[1].Text != "NULL" || !row[3].Binary || !strings.Contains(row[3].Text, "2 bytes") {
		t.Fatalf("row: %+v", row)
	}
}

func TestReadFilter(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	result, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 50, Where: `name LIKE 'user1%' AND score > 12`, OrderBy: `name DESC`})
	if err != nil || result.Total != 7 || result.Rows[0][1].Text != "user19" {
		t.Fatalf("filter: total=%d err=%v rows=%v", result.Total, err, result.Rows)
	}
	for _, where := range []string{`1=1; DROP TABLE users`, `1=1) OR (1=1`, `1=1 -- x`, `name = 'a' OR 1 IN (SELECT 1 FROM users) UPDATE`, `nosuchcolumn = 1`, `(`} {
		_, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 5, Where: where})
		if !errors.Is(err, ErrBadFilter) {
			t.Errorf("%q: want ErrBadFilter, got %v", where, err)
		}
	}
	if _, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 5, OrderBy: `id LIMIT 1`}); !errors.Is(err, ErrBadFilter) {
		t.Errorf("order by with LIMIT: %v", err)
	}
	// Whatever happened above, the table is intact.
	if result, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 1}); err != nil || result.Total != 26 {
		t.Fatalf("table damaged: %v %v", result.Total, err)
	}
}

func TestReadUnknownTableAndSchema(t *testing.T) {
	db, _ := openFixture(t, false)
	for _, target := range [][2]string{{"main", "nope"}, {"other", "users"}, {"main", `users"; DROP TABLE users; --`}} {
		if _, err := db.Read(context.Background(), target[0], target[1], ReadRequest{Limit: 1}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%v: %v", target, err)
		}
	}
}

func TestDescribe(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	info, err := db.Describe(ctx, "main", "users")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Columns) != 4 || info.Columns[0].Name != "id" || info.Columns[0].PK != 1 || info.Columns[2].Default == nil || *info.Columns[2].Default != "1.5" {
		t.Fatalf("columns: %+v", info.Columns)
	}
	if key := info.PrimaryKey(); len(key) != 1 || key[0].Name != "id" {
		t.Fatalf("pk: %+v", key)
	}
	if len(info.Indexes) != 1 || !info.Indexes[0].Unique || info.Indexes[0].Definition != "(name)" {
		t.Fatalf("indexes: %+v", info.Indexes)
	}
	if !strings.Contains(info.DDL, "CREATE TABLE users") || !strings.Contains(info.DDL, "CREATE UNIQUE INDEX users_name") {
		t.Fatalf("ddl: %s", info.DDL)
	}
	posts, err := db.Describe(ctx, "main", "posts")
	if err != nil || len(posts.ForeignKeys) != 1 || posts.ForeignKeys[0].Definition != "(user_id) → users(id)" {
		t.Fatalf("fk: %+v %v", posts.ForeignKeys, err)
	}
	if fk := posts.ForeignKeys[0]; fk.Columns[0] != "user_id" || fk.RefTable != "users" || len(fk.RefColumns) != 1 || fk.RefColumns[0] != "id" {
		t.Fatalf("structured fk: %+v", fk)
	}
	weird, err := db.Describe(ctx, "main", `we"ird`)
	if err != nil || len(weird.Columns) != 2 {
		t.Fatalf("weird: %+v %v", weird, err)
	}
	view, err := db.Describe(ctx, "main", "names")
	if err != nil || !view.Table.View || !strings.Contains(view.DDL, "CREATE VIEW names") {
		t.Fatalf("view: %+v %v", view, err)
	}
}

func TestReadOnlyHandleBlocksWritingFilters(t *testing.T) {
	// Even a fragment that slipped past the checker cannot write: the read
	// handle is opened read-only.
	db, _ := openFixture(t, false)
	if _, err := db.read.Exec(`DELETE FROM users`); err == nil {
		t.Fatal("read handle wrote")
	}
	ro, _ := openFixture(t, true)
	if _, err := ro.Read(context.Background(), "main", "users", ReadRequest{Limit: 1}); err != nil {
		t.Fatal(err)
	}
}
