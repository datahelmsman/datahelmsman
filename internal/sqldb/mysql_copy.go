package sqldb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// same tells whether both sides are one server; the databases may still differ.
func (mysqlDialect) same(ctx context.Context, source, target Querier) (bool, error) {
	const query = `SELECT CONCAT_WS('/', @@hostname, @@port, @@datadir)`
	var a, b string
	if err := source.QueryRowContext(ctx, query).Scan(&a); err != nil {
		return false, err
	}
	err := target.QueryRowContext(ctx, query).Scan(&b)
	return a == b, err
}

func (mysqlDialect) target(ctx context.Context, conn *sql.Conn) (*sql.Tx, error) {
	for _, setting := range []string{
		"SET NAMES utf8mb4", "SET SESSION time_zone = '+00:00'",
		// Strict: a value that does not fit ends the copy instead of being cut.
		"SET SESSION sql_mode = 'NO_AUTO_VALUE_ON_ZERO,STRICT_ALL_TABLES'",
		"SET SESSION foreign_key_checks = 0", "SET SESSION lock_wait_timeout = 10",
	} {
		if _, err := conn.ExecContext(ctx, setting); err != nil {
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	}
	return conn.BeginTx(ctx, nil)
}

func (d mysqlDialect) blockers(ctx context.Context, source, target Querier, set copySet, into string, replaced []Table) ([]string, error) {
	var blockers []string
	isReplaced := func(schema, name string) bool {
		return schema == into && slices.ContainsFunc(replaced, func(t Table) bool { return t.Name == name })
	}
	for _, table := range replaced {
		if table.View {
			continue
		}
		triggers, err := textColumn(ctx, target, `SELECT trigger_name FROM information_schema.triggers
			WHERE event_object_schema = ? AND event_object_table = ? ORDER BY trigger_name`, into, table.Name)
		if err != nil {
			return nil, fmt.Errorf("triggers of %s: %w", table.Name, err)
		}
		if len(triggers) > 0 {
			blockers = append(blockers, fmt.Sprintf("%s has triggers in the target that would be lost: %s", table.Name, strings.Join(triggers, ", ")))
		}
		// A key of a table that stays would follow the old table when it is
		// renamed away.
		rows, err := target.QueryContext(ctx, `SELECT DISTINCT table_schema, table_name FROM information_schema.key_column_usage
			WHERE referenced_table_schema = ? AND referenced_table_name = ?`, into, table.Name)
		if err != nil {
			return nil, fmt.Errorf("references to %s: %w", table.Name, err)
		}
		for rows.Next() {
			var schema, name string
			if err := rows.Scan(&schema, &name); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if !isReplaced(schema, name) {
				blockers = append(blockers, fmt.Sprintf("%s.%s, which is not copied, references %s", schema, name, table.Name))
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	// What the copied tables reference has to be there.
	for _, info := range set.tables {
		keys, err := d.ForeignKeys(ctx, source, info.Table)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			schema := key.RefSchema
			if schema == set.schema {
				if slices.ContainsFunc(set.tables, func(t TableInfo) bool { return t.Table.Name == key.RefTable }) {
					continue
				}
				schema = into
			}
			var found int
			if err := target.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ? AND table_name = ?`,
				schema, key.RefTable).Scan(&found); err != nil {
				return nil, fmt.Errorf("reference of %s: %w", info.Table.Name, err)
			}
			if found == 0 {
				blockers = append(blockers, fmt.Sprintf("%s references %s.%s, which the target lacks", info.Table.Name, schema, key.RefTable))
			}
		}
	}
	return blockers, nil
}

// withoutForeignKeys drops the key lines of a SHOW CREATE TABLE statement.
func withoutForeignKeys(ddl string) string {
	lines := slices.DeleteFunc(strings.Split(ddl, "\n"), func(line string) bool {
		line = strings.TrimSpace(line)
		return strings.HasPrefix(line, "CONSTRAINT `") && strings.Contains(line, "` FOREIGN KEY (")
	})
	for index := 1; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], ")") {
			lines[index-1] = strings.TrimSuffix(lines[index-1], ",")
			break
		}
	}
	return strings.Join(lines, "\n")
}

// swap builds the tables in a staging database, exchanges them with one RENAME
// TABLE and then adds keys and views. If that last step fails, it exchanges
// back. The old tables are only dropped after everything worked.
func (d mysqlDialect) swap(ctx context.Context, job copyJob) (err error) {
	suffix := strings.ToLower(rand.Text()[:8])
	staging, old := "dhm_staging_"+suffix, "dhm_old_"+suffix
	run := func(ctx context.Context, statements ...string) error { return execAll(ctx, job.conn, statements) }
	// cleanup uses the pool: the copy's connection is gone after a cancel.
	cleanup := func(statement string) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, err := job.target.sql.ExecContext(ctx, statement)
		return err
	}

	// Everything read from the source comes first.
	var tables, keys, views []string
	for _, info := range job.set.tables {
		var name, ddl string
		if err := job.from.QueryRowContext(ctx, "SHOW CREATE TABLE "+d.QuoteTable(info.Table.Schema, info.Table.Name)).Scan(&name, &ddl); err != nil {
			return fmt.Errorf("definition of %s: %w", info.Table.Name, err)
		}
		tables = append(tables, withoutForeignKeys(ddl))
		list, err := d.ForeignKeys(ctx, job.from, info.Table)
		if err != nil {
			return err
		}
		for _, key := range list {
			definition := key.Definition
			if key.RefSchema == job.set.schema {
				definition = strings.Replace(definition, d.QuoteTable(key.RefSchema, key.RefTable), d.QuoteTable(job.into, key.RefTable), 1)
			}
			keys = append(keys, "ALTER TABLE "+d.QuoteTable(job.into, info.Table.Name)+" ADD CONSTRAINT "+d.QuoteIdent(key.Name)+" "+definition)
		}
	}
	ordered, err := d.views(ctx, job.from, job.set.views)
	if err != nil {
		return err
	}
	for _, statement := range ordered {
		if !strings.HasPrefix(statement, "USE ") {
			views = append(views, statement)
		}
	}

	if err := run(ctx, "CREATE DATABASE "+d.QuoteIdent(staging)+" CHARACTER SET utf8mb4"); err != nil {
		return err
	}
	defer func() { _ = cleanup("DROP DATABASE IF EXISTS " + d.QuoteIdent(staging)) }()
	if err := run(ctx, append([]string{"USE " + d.QuoteIdent(staging)}, tables...)...); err != nil {
		return err
	}
	if job.dryRun {
		return nil
	}
	for done, info := range job.set.tables {
		if err := job.rows(done, info, staging); err != nil {
			return err
		}
	}

	// From here on a cancel is not followed: the target is never left between.
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)

	var renames, back []string
	var replacedViews []Table
	for _, table := range job.replaced {
		if table.View {
			replacedViews = append(replacedViews, table)
			continue
		}
		renames = append(renames, d.QuoteTable(job.into, table.Name)+" TO "+d.QuoteTable(old, table.Name))
		back = append(back, d.QuoteTable(old, table.Name)+" TO "+d.QuoteTable(job.into, table.Name))
	}
	// Kept to put them back, a view after those it reads from.
	ordered, err = d.views(ctx, job.conn, replacedViews)
	if err != nil {
		return err
	}
	var oldViews []string
	for _, statement := range ordered {
		if !strings.HasPrefix(statement, "USE ") {
			oldViews = append(oldViews, statement)
		}
	}
	for _, info := range job.set.tables {
		name := info.Table.Name
		renames = append(renames, d.QuoteTable(staging, name)+" TO "+d.QuoteTable(job.into, name))
		back = append([]string{d.QuoteTable(job.into, name) + " TO " + d.QuoteTable(staging, name)}, back...)
	}

	var existed int
	if err := job.conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = ?`, job.into).Scan(&existed); err != nil {
		return err
	}
	if err := run(ctx, "CREATE DATABASE IF NOT EXISTS "+d.QuoteIdent(job.into)+" CHARACTER SET utf8mb4",
		"CREATE DATABASE "+d.QuoteIdent(old), "USE "+d.QuoteIdent(job.into)); err != nil {
		return err
	}
	// restore brings the old views back and, after a failure, removes what was
	// only made for the copy.
	restore := func() error {
		failed := run(ctx, oldViews...)
		if failed == nil {
			failed = cleanup("DROP DATABASE " + d.QuoteIdent(old))
		}
		if failed == nil && existed == 0 {
			failed = cleanup("DROP DATABASE " + d.QuoteIdent(job.into))
		}
		return failed
	}
	abort := func(cause error) error {
		if err := restore(); err != nil {
			return errors.Join(cause, fmt.Errorf("the tables are as before, but cleaning up failed: %w", err))
		}
		return cause
	}

	for _, table := range job.replaced {
		if table.View {
			if err := run(ctx, "DROP VIEW "+d.QuoteTable(job.into, table.Name)); err != nil {
				return abort(err)
			}
		}
	}
	if len(renames) > 0 {
		if err := run(ctx, "RENAME TABLE "+strings.Join(renames, ", ")); err != nil {
			return abort(err) // one statement: nothing was renamed
		}
	}

	// The new tables are in place: keys (checked against the rows) and views.
	err = run(ctx, append(append([]string{"SET SESSION foreign_key_checks = 1"}, keys...), views...)...)
	if err == nil {
		if err := cleanup("DROP DATABASE " + d.QuoteIdent(old)); err != nil {
			return fmt.Errorf("copied, but the old tables are still in %s: %w", old, err)
		}
		return nil
	}

	cause := err
	undo := []string{"SET SESSION foreign_key_checks = 0"}
	for _, view := range job.set.views {
		undo = append(undo, "DROP VIEW IF EXISTS "+d.QuoteTable(job.into, view.Name))
	}
	if len(back) > 0 {
		undo = append(undo, "RENAME TABLE "+strings.Join(back, ", "))
	}
	if err := run(ctx, undo...); err != nil {
		return errors.Join(cause, fmt.Errorf("restoring the target failed, the old tables are in %s: %w", old, err))
	}
	return abort(cause)
}
