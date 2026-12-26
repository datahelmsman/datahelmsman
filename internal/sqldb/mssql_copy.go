package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// same asks the servers. tempdb is created anew at every start, so its date
// tells two servers of one name apart.
func (mssqlDialect) same(ctx context.Context, source, target Querier) (bool, error) {
	const query = `SELECT CONCAT(CAST(SERVERPROPERTY('ServerName') AS nvarchar(200)), '/', DB_NAME(), '/',
		(SELECT CONVERT(varchar(30), create_date, 126) FROM sys.databases WHERE name = 'tempdb'))`
	var a, b string
	if err := source.QueryRowContext(ctx, query).Scan(&a); err != nil {
		return false, err
	}
	err := target.QueryRowContext(ctx, query).Scan(&b)
	return a == b, err
}

func (mssqlDialect) target(ctx context.Context, conn *sql.Conn) (*sql.Tx, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin copy: %w", err)
	}
	for _, setting := range []string{
		// Any error ends the whole transaction.
		"SET XACT_ABORT ON", "SET LOCK_TIMEOUT 10000",
		"SET DATEFORMAT ymd", "SET QUOTED_IDENTIFIER ON", "SET ANSI_NULLS ON", "SET ANSI_PADDING ON",
	} {
		if _, err := tx.ExecContext(ctx, setting); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	}
	return tx, nil
}

func (d mssqlDialect) notes(set copySet) []string {
	var notes []string
	for _, info := range set.tables {
		for _, column := range info.Columns {
			if mssqlBase(column.Type) == "sql_variant" {
				notes = append(notes, fmt.Sprintf("the values of %s.%s (sql_variant) are not copied", info.Table.Name, column.Name))
			}
		}
	}
	return notes
}

func (d mssqlDialect) blockers(ctx context.Context, _, target Querier, _ copySet, _ string, replaced []Table) ([]string, error) {
	var blockers []string
	for _, table := range replaced {
		triggers, err := textColumn(ctx, target, `SELECT name FROM sys.triggers WHERE parent_id = OBJECT_ID(@p1) ORDER BY name`, d.object(table))
		if err != nil {
			return nil, fmt.Errorf("triggers of %s: %w", table.Name, err)
		}
		if len(triggers) > 0 {
			blockers = append(blockers, fmt.Sprintf("%s has triggers in the target that would be lost: %s", table.Name, strings.Join(triggers, ", ")))
		}
	}
	return blockers, nil
}

// drops removes the foreign keys of the replaced tables first, so their order
// does not matter. A key of another table still makes the drop fail.
func (d mssqlDialect) drops(ctx context.Context, target Querier, replaced []Table) ([]string, error) {
	var keys, views, tables []string
	for _, table := range replaced {
		if table.View {
			views = append(views, "DROP VIEW "+d.QuoteTable(table.Schema, table.Name))
			continue
		}
		own, err := d.foreignKeys(ctx, target, table)
		if err != nil {
			return nil, err
		}
		for _, key := range own {
			keys = append(keys, "ALTER TABLE "+d.QuoteTable(table.Schema, table.Name)+" DROP CONSTRAINT "+d.QuoteIdent(key.name))
		}
		tables = append(tables, "DROP TABLE "+d.QuoteTable(table.Schema, table.Name))
	}
	return append(append(views, keys...), tables...), nil
}

func (d mssqlDialect) structure(ctx context.Context, q Querier, set copySet) ([]string, error) {
	return d.pre(ctx, q, []string{set.schema}, set.tables)
}

func (d mssqlDialect) finish(ctx context.Context, q Querier, set copySet) ([]string, error) {
	statements, err := d.post(ctx, q, nil, set.tables)
	if err != nil {
		return nil, err
	}
	views, err := d.views(ctx, q, set.views)
	if err != nil {
		return nil, err
	}
	return append(statements, views...), nil
}

// verify makes sure every view arrived under its name: SQL Server keeps the
// text a view was created with, which need not name the schema.
func (d mssqlDialect) verify(ctx context.Context, tx *sql.Tx, set copySet) error {
	for _, view := range set.views {
		var found bool
		if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN OBJECT_ID(@p1, 'V') IS NULL THEN 0 ELSE 1 END`, d.object(view)).Scan(&found); err != nil {
			return fmt.Errorf("check view %s: %w", view.Name, err)
		}
		if !found {
			return fmt.Errorf("%w: the definition of view %s does not create it in schema %s", ErrCopyBlocked, view.Name, view.Schema)
		}
	}
	return nil
}
