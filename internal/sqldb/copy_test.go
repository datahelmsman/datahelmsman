package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func liteWith(t *testing.T, statements ...string) *DB {
	t.Helper()
	dir := t.TempDir()
	raw, err := sql.Open("sqlite", filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("CREATE TABLE zz_marker (x); DROP TABLE zz_marker"); err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	_ = raw.Close()
	db, err := Open(context.Background(), "sqlite", "db", Options{SQLiteDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func count(t *testing.T, db *DB, query string) int {
	t.Helper()
	var n int
	if err := db.sql.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

var liteSource = []string{
	`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL)`,
	`CREATE TABLE posts (id INTEGER PRIMARY KEY, author INTEGER REFERENCES users(id), body BLOB)`,
	`CREATE INDEX posts_author ON posts(author)`,
	`CREATE VIEW z_names AS SELECT name FROM users`,
	`CREATE VIEW a_over AS SELECT * FROM z_names`,
	`CREATE TRIGGER stamp AFTER INSERT ON posts BEGIN SELECT 1; END`,
	`INSERT INTO users (name) VALUES ('ann'), ('bob ''b''')`,
	`INSERT INTO posts VALUES (1, 2, x'00ff')`,
}

func TestSQLiteCopySchema(t *testing.T) {
	ctx := context.Background()
	source := liteWith(t, liteSource...)
	target := liteWith(t, `CREATE TABLE users (id INTEGER PRIMARY KEY, old TEXT)`, `INSERT INTO users VALUES (9, 'mine')`,
		`CREATE TABLE keep (x)`, `INSERT INTO keep VALUES (1)`)
	scope := CopyScope{Schema: "main"}

	plan, err := Copy(ctx, source, target, scope, CopyOptions{DryRun: true})
	if err != nil || len(plan.Blockers) != 0 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if len(plan.Create) != 3 || len(plan.Replace) != 1 || plan.Replace[0].Rows != 1 {
		t.Errorf("plan: %+v", plan)
	}
	if count(t, target, `SELECT COUNT(*) FROM users WHERE old = 'mine'`) != 1 || count(t, target, `SELECT COUNT(*) FROM sqlite_master`) != 2 {
		t.Fatal("a dry run changed the target")
	}
	if _, err := Copy(ctx, source, target, scope, CopyOptions{}); !errors.Is(err, ErrCopyExists) {
		t.Errorf("without consent: %v", err)
	}

	var seen []string
	options := CopyOptions{Replace: true, Progress: func(_, _ int, table string, _ int64) { seen = append(seen, table) }}
	for range 2 { // and once more over the copy
		if _, err := Copy(ctx, source, target, scope, options); err != nil {
			t.Fatal(err)
		}
	}
	if count(t, target, `SELECT COUNT(*) FROM a_over`) != 2 || count(t, target, `SELECT COUNT(*) FROM posts WHERE body = x'00ff'`) != 1 ||
		count(t, target, `SELECT COUNT(*) FROM keep`) != 1 || count(t, target, `SELECT seq FROM sqlite_sequence WHERE name = 'users'`) != 2 {
		t.Error("copy is incomplete")
	}
	if count(t, target, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('posts_author', 'stamp')`) != 2 || len(seen) == 0 {
		t.Error("index, trigger or progress missing")
	}
}

// Whatever goes wrong, the target stays as it was.
func TestSQLiteCopyFailureKeepsTheTarget(t *testing.T) {
	old := []string{`CREATE TABLE users (id INTEGER PRIMARY KEY, old TEXT)`, `INSERT INTO users VALUES (9, 'mine')`}
	untouched := func(t *testing.T, target *DB) {
		t.Helper()
		if count(t, target, `SELECT COUNT(*) FROM users WHERE old = 'mine'`) != 1 {
			t.Error("the target changed")
		}
	}
	replace := CopyOptions{Replace: true}

	t.Run("failing row", func(t *testing.T) {
		// The check was added after the bad row, which the copy then meets.
		source := liteWith(t, `PRAGMA ignore_check_constraints = 1`, `CREATE TABLE users (n INTEGER CHECK (n > 0))`, `INSERT INTO users VALUES (1), (-1)`)
		target := liteWith(t, old...)
		if _, err := Copy(context.Background(), source, target, CopyScope{Schema: "main"}, replace); err == nil {
			t.Fatal("no error")
		}
		untouched(t, target)
	})
	t.Run("cancelled", func(t *testing.T) {
		source, target := liteWith(t, liteSource...), liteWith(t, old...)
		ctx, cancel := context.WithCancel(context.Background())
		options := replace
		options.Progress = func(int, int, string, int64) { cancel() }
		if _, err := Copy(ctx, source, target, CopyScope{Schema: "main"}, options); err == nil {
			t.Fatal("no error")
		}
		untouched(t, target)
	})
	t.Run("broken reference from a kept table", func(t *testing.T) {
		source := liteWith(t, liteSource...)
		target := liteWith(t, `CREATE TABLE users (id INTEGER PRIMARY KEY, old TEXT)`, `INSERT INTO users VALUES (9, 'mine')`,
			`CREATE TABLE notes (u REFERENCES users(id))`, `INSERT INTO notes VALUES (9)`)
		_, err := Copy(context.Background(), source, target, CopyScope{Schema: "main", Table: "users"}, replace)
		if !errors.Is(err, ErrCopyBlocked) {
			t.Fatalf("error: %v", err)
		}
		untouched(t, target)
	})
	t.Run("trigger of the target", func(t *testing.T) {
		source := liteWith(t, liteSource...)
		target := liteWith(t, append([]string{`CREATE TABLE users (id INTEGER PRIMARY KEY, old TEXT)`, `INSERT INTO users VALUES (9, 'mine')`},
			`CREATE TRIGGER mine AFTER DELETE ON users BEGIN SELECT 1; END`)...)
		plan, err := Copy(context.Background(), source, target, CopyScope{Schema: "main"}, CopyOptions{DryRun: true})
		if err != nil || len(plan.Blockers) != 1 || !strings.Contains(plan.Blockers[0], "mine") {
			t.Errorf("plan: %+v %v", plan, err)
		}
		if _, err := Copy(context.Background(), source, target, CopyScope{Schema: "main"}, replace); !errors.Is(err, ErrCopyBlocked) {
			t.Errorf("error: %v", err)
		}
		untouched(t, target)
	})
	t.Run("itself", func(t *testing.T) {
		db := liteWith(t, old...)
		if _, err := Copy(context.Background(), db, db, CopyScope{Schema: "main"}, replace); !errors.Is(err, ErrCopyBlocked) {
			t.Errorf("error: %v", err)
		}
		untouched(t, db)
	})
}
