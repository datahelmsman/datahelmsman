//go:build integration

package sqldb

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestPostgresCopy(t *testing.T) {
	ctx := context.Background()
	admin := openPG(t, false)
	exec := func(db *DB, statements ...string) {
		t.Helper()
		for _, statement := range statements {
			if _, err := db.sql.ExecContext(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	}
	database := func(name string) *DB {
		t.Helper()
		exec(admin, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`, `CREATE DATABASE `+name)
		t.Cleanup(func() { exec(admin, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) })
		db, err := Open(ctx, "postgres", strings.Replace(os.Getenv("DATAHELMSMAN_TEST_PG_URI"), "/datahelmsman_dev", "/"+name, 1), Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	source, target := database("datahelmsman_copy_from"), database("datahelmsman_copy_to")
	exec(source,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.users (id serial PRIMARY KEY, name text NOT NULL, born timestamptz, tags text[])`,
		`CREATE TABLE app.posts (id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, author int REFERENCES app.users, body bytea)`,
		`CREATE INDEX posts_author ON app.posts (author)`,
		`CREATE VIEW app.names AS SELECT name FROM app.users`,
		`CREATE VIEW app.a_over AS SELECT * FROM app.names`,
		`INSERT INTO app.users (name, born, tags) VALUES ('ann', '2000-01-02 03:04:05.123456+02', '{a,"b c"}'), (E'bob ''b''\\', NULL, NULL)`,
		`INSERT INTO app.posts (author, body) VALUES (2, '\x00ff')`,
	)
	scope := CopyScope{Schema: "app"}
	// The fingerprint of everything the copy has to bring.
	const state = `SELECT (SELECT string_agg(u::text, ';' ORDER BY id) FROM app.users u) || (SELECT string_agg(p::text, ';' ORDER BY id) FROM app.posts p)`
	read := func(db *DB) string {
		t.Helper()
		var s string
		if err := db.sql.QueryRowContext(ctx, state).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	plan, err := Copy(ctx, source, target, scope, CopyOptions{DryRun: true})
	if err != nil || len(plan.Blockers) != 0 || len(plan.Create) != 4 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if found, _ := target.Schemas(ctx); contains(found, "app") {
		t.Fatal("a dry run left something behind")
	}
	if _, err := Copy(ctx, source, target, scope, CopyOptions{}); err != nil {
		t.Fatal(err)
	}
	if read(target) != read(source) {
		t.Errorf("copied:\n%s\nwant:\n%s", read(target), read(source))
	}
	if _, err := Copy(ctx, source, target, scope, CopyOptions{}); !errors.Is(err, ErrCopyExists) {
		t.Errorf("without consent: %v", err)
	}
	for range 2 {
		if _, err := Copy(ctx, source, target, scope, CopyOptions{Replace: true}); err != nil {
			t.Fatal(err)
		}
	}
	// Counters continue where the source is.
	exec(target, `INSERT INTO app.users (name) VALUES ('cy')`, `INSERT INTO app.posts (author) VALUES (3)`)
	exec(target, `DELETE FROM app.posts WHERE id = 2`, `DELETE FROM app.users WHERE id = 3`)

	// Something else in the target depends on a table: never cascade.
	exec(target, `UPDATE app.users SET name = 'mine' WHERE id = 1`,
		`CREATE VIEW public.kept AS SELECT name FROM app.users`)
	plan, err = Copy(ctx, source, target, scope, CopyOptions{DryRun: true})
	if err != nil || len(plan.Blockers) != 1 || !strings.Contains(plan.Blockers[0], "depend") {
		t.Errorf("dependency: %+v %v", plan, err)
	}
	before := read(target)
	if _, err := Copy(ctx, source, target, scope, CopyOptions{Replace: true}); err == nil {
		t.Error("replaced a table something depends on")
	}
	if read(target) != before {
		t.Error("the target changed")
	}
	exec(target, `DROP VIEW public.kept`)

	// A row that fails late: nothing of the old target may be lost.
	exec(source, `ALTER TABLE app.users ADD CONSTRAINT short CHECK (length(name) < 4) NOT VALID`)
	if _, err := Copy(ctx, source, target, scope, CopyOptions{Replace: true}); err == nil {
		t.Error("a bad row was accepted")
	}
	if read(target) != before {
		t.Error("the target changed after a failed row")
	}
	exec(source, `ALTER TABLE app.users DROP CONSTRAINT short`)

	// One table, with the sequence it uses.
	single := database("datahelmsman_copy_one")
	if _, err := Copy(ctx, source, single, CopyScope{Schema: "app", Table: "users"}, CopyOptions{}); err != nil {
		t.Fatal(err)
	}
	exec(single, `INSERT INTO app.users (name) VALUES ('cy')`)
	if _, err := Copy(ctx, source, single, CopyScope{Schema: "app", Table: "users"}, CopyOptions{Replace: true}); err != nil {
		t.Fatal(err)
	}

	// A type the target lacks is reported before anything happens.
	exec(source, `CREATE TYPE app.mood AS ENUM ('ok')`, `CREATE TABLE app.moods (m app.mood)`)
	plan, err = Copy(ctx, source, single, CopyScope{Schema: "app", Table: "moods"}, CopyOptions{DryRun: true})
	if err != nil || len(plan.Blockers) != 1 || !strings.Contains(plan.Blockers[0], "mood") {
		t.Errorf("missing type: %+v %v", plan, err)
	}

	if _, err := Copy(ctx, source, source, scope, CopyOptions{Replace: true}); !errors.Is(err, ErrCopyBlocked) {
		t.Errorf("itself: %v", err)
	}

	// The dev fixtures, with what a real schema brings along.
	full := database("datahelmsman_copy_dev")
	for _, schema := range []string{"public", "shop"} {
		if _, err := Copy(ctx, admin, full, CopyScope{Schema: schema}, CopyOptions{}); err != nil {
			t.Errorf("fixture schema %s: %v", schema, err)
		}
	}
}
