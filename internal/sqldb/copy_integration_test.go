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

func TestMSSQLCopy(t *testing.T) {
	ctx := context.Background()
	admin := openMS(t, false)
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
		drop := `IF DB_ID('` + name + `') IS NOT NULL BEGIN ALTER DATABASE ` + name + ` SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE ` + name + ` END`
		exec(admin, drop, `CREATE DATABASE `+name)
		t.Cleanup(func() { exec(admin, drop) })
		uri := strings.Replace(os.Getenv("DATAHELMSMAN_TEST_MSSQL_URI"), "database=datahelmsman_dev", "database="+name, 1)
		db, err := Open(ctx, "mssql", uri, Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	source, target := database("datahelmsman_copy_from"), database("datahelmsman_copy_to")
	exec(source,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.users (id int IDENTITY(1,1) PRIMARY KEY, name nvarchar(50) NOT NULL, born datetime2, score decimal(10,3) DEFAULT 1)`,
		`CREATE TABLE app.posts (id int PRIMARY KEY, author int REFERENCES app.users(id), body varbinary(max))`,
		`CREATE INDEX posts_author ON app.posts (author)`,
		`CREATE VIEW app.names AS SELECT name FROM app.users`,
		`INSERT INTO app.users (name, born) VALUES (N'ann ü', '2000-01-02T03:04:05.1234567'), (N'bob ''b''', NULL)`,
		`INSERT INTO app.posts VALUES (1, 2, 0x00ff)`,
	)
	scope := CopyScope{Schema: "app"}
	read := func(db *DB) string {
		t.Helper()
		var s string
		if err := db.sql.QueryRowContext(ctx, `SELECT CONCAT((SELECT * FROM app.users ORDER BY id FOR JSON PATH, INCLUDE_NULL_VALUES),
			(SELECT * FROM app.posts ORDER BY id FOR JSON PATH))`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	plan, err := Copy(ctx, source, target, scope, CopyOptions{DryRun: true})
	if err != nil || len(plan.Blockers) != 0 || len(plan.Create) != 3 {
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
	if _, err := Copy(ctx, source, target, scope, CopyOptions{Replace: true}); err != nil {
		t.Fatal(err)
	}

	// A key of a table that is not copied: the users cannot be replaced.
	exec(target, `UPDATE app.users SET name = N'mine' WHERE id = 1`, `CREATE TABLE dbo.kept (u int REFERENCES app.users(id))`)
	before := read(target)
	plan, err = Copy(ctx, source, target, scope, CopyOptions{DryRun: true})
	if err != nil || len(plan.Blockers) != 1 {
		t.Errorf("dependency: %+v %v", plan, err)
	}
	if _, err := Copy(ctx, source, target, scope, CopyOptions{Replace: true}); err == nil {
		t.Error("replaced a referenced table")
	}
	if read(target) != before {
		t.Error("the target changed")
	}
	exec(target, `DROP TABLE dbo.kept`)

	// A row that fails late: nothing of the old target may be lost.
	exec(source, `ALTER TABLE app.users WITH NOCHECK ADD CONSTRAINT short CHECK (LEN(name) < 4)`)
	if _, err := Copy(ctx, source, target, scope, CopyOptions{Replace: true}); err == nil {
		t.Error("a bad row was accepted")
	}
	if read(target) != before {
		t.Error("the target changed after a failed row")
	}
	exec(source, `ALTER TABLE app.users DROP CONSTRAINT short`)

	if _, err := Copy(ctx, source, source, scope, CopyOptions{Replace: true}); !errors.Is(err, ErrCopyBlocked) {
		t.Errorf("itself: %v", err)
	}

	// The dev fixtures.
	full := database("datahelmsman_copy_dev")
	schemas, err := admin.Schemas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, schema := range schemas {
		if _, err := Copy(ctx, admin, full, CopyScope{Schema: schema}, CopyOptions{}); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("fixture schema %s: %v", schema, err)
		}
	}
}

func TestMySQLCopy(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		ctx := context.Background()
		// Creating databases and granting on them needs the administrator.
		root := openMy(t, kind, strings.Replace(uri, "datahelmsman:datahelmsman@", "root:datahelmsman@", 1), false)
		exec := func(statements ...string) {
			t.Helper()
			for _, statement := range statements {
				if _, err := root.sql.ExecContext(ctx, statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
		}
		drop := func() {
			exec(`SET foreign_key_checks = 0`, `DROP DATABASE IF EXISTS copy_from`, `DROP DATABASE IF EXISTS copy_to`, `SET foreign_key_checks = 1`)
		}
		drop()
		t.Cleanup(drop)
		exec(`CREATE DATABASE copy_from`,
			`CREATE TABLE copy_from.users (id int AUTO_INCREMENT PRIMARY KEY, name varchar(50) NOT NULL, born timestamp NULL, data blob) DEFAULT CHARSET=utf8mb4`,
			`CREATE TABLE copy_from.posts (id int PRIMARY KEY, author int, CONSTRAINT posts_author FOREIGN KEY (author) REFERENCES copy_from.users (id))`,
			`CREATE VIEW copy_from.names AS SELECT name FROM copy_from.users`,
			`CREATE VIEW copy_from.a_over AS SELECT * FROM copy_from.names`,
			`INSERT INTO copy_from.users (name, born, data) VALUES ('ann ü', '2000-01-02 03:04:05', 0x00ff), ('bob ''b''\\', NULL, NULL)`,
			`INSERT INTO copy_from.posts VALUES (1, 2)`)
		// Another database name in the target, as stages often have.
		scope := CopyScope{Schema: "copy_from", Target: "copy_to"}
		read := func() string {
			t.Helper()
			var s string
			if err := root.sql.QueryRowContext(ctx, `SELECT CONCAT(
				(SELECT GROUP_CONCAT(CONCAT_WS(',', id, name, born, HEX(data)) ORDER BY id) FROM copy_to.users), '|',
				(SELECT GROUP_CONCAT(CONCAT_WS(',', id, author) ORDER BY id) FROM copy_to.posts))`).Scan(&s); err != nil {
				t.Fatal(err)
			}
			return s
		}
		leftovers := func() {
			t.Helper()
			var n int
			if err := root.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name LIKE 'dhm\_%'`).Scan(&n); err != nil || n != 0 {
				t.Errorf("%d staging or old databases left, %v", n, err)
			}
		}
		keys := func() {
			t.Helper()
			var referenced string
			err := root.sql.QueryRowContext(ctx, `SELECT referenced_table_schema FROM information_schema.key_column_usage
				WHERE table_schema = 'copy_to' AND constraint_name = 'posts_author'`).Scan(&referenced)
			if err != nil || referenced != "copy_to" {
				t.Errorf("foreign key references %q, %v", referenced, err)
			}
		}

		plan, err := Copy(ctx, root, root, scope, CopyOptions{DryRun: true})
		if err != nil || len(plan.Blockers) != 0 || len(plan.Create) != 4 {
			t.Fatalf("plan: %+v %v", plan, err)
		}
		if found, _ := root.Schemas(ctx); contains(found, "copy_to") {
			t.Fatal("a dry run left something behind")
		}
		leftovers()
		if _, err := Copy(ctx, root, root, scope, CopyOptions{}); err != nil {
			t.Fatal(err)
		}
		copied := read()
		if !strings.Contains(copied, "ann ü,2000-01-02 03:04:05,00FF") || !strings.HasSuffix(copied, "|1,2") {
			t.Errorf("copied: %s", copied)
		}
		keys()
		if _, err := Copy(ctx, root, root, scope, CopyOptions{}); !errors.Is(err, ErrCopyExists) {
			t.Errorf("without consent: %v", err)
		}
		if _, err := Copy(ctx, root, root, scope, CopyOptions{Replace: true}); err != nil {
			t.Fatal(err)
		}
		keys()
		leftovers()

		// A key of a table that is not copied blocks.
		exec(`UPDATE copy_to.users SET name = 'mine' WHERE id = 1`,
			`CREATE TABLE copy_to.kept (u int, FOREIGN KEY (u) REFERENCES copy_to.users (id))`)
		before := read()
		if _, err := Copy(ctx, root, root, scope, CopyOptions{Replace: true}); !errors.Is(err, ErrCopyBlocked) {
			t.Errorf("dependency: %v", err)
		}
		exec(`DROP TABLE copy_to.kept`)

		// A key that fails after the tables were exchanged: they come back.
		exec(`SET foreign_key_checks = 0`, `INSERT INTO copy_from.posts VALUES (2, 99)`, `SET foreign_key_checks = 1`)
		if _, err := Copy(ctx, root, root, scope, CopyOptions{Replace: true}); err == nil {
			t.Error("a broken reference was accepted")
		}
		if got := read(); got != before {
			t.Errorf("the target changed: %s, want %s", got, before)
		}
		keys()
		leftovers()
		var n int
		if err := root.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM copy_to.a_over`).Scan(&n); err != nil || n != 2 {
			t.Errorf("views after restoring: %d %v", n, err)
		}
		exec(`DELETE FROM copy_from.posts WHERE id = 2`)

		// One table that references one already there.
		if _, err := Copy(ctx, root, root, CopyScope{Schema: "copy_from", Table: "posts", Target: "copy_to"}, CopyOptions{Replace: true}); err != nil {
			t.Fatal(err)
		}
		keys()

		if _, err := Copy(ctx, root, root, CopyScope{Schema: "copy_from"}, CopyOptions{Replace: true}); !errors.Is(err, ErrCopyBlocked) {
			t.Errorf("itself: %v", err)
		}
		leftovers()
	})
}
