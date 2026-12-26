package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// same asks the servers, as two addresses may lead to one database.
func (postgresDialect) same(ctx context.Context, source, target Querier) (bool, error) {
	const query = `SELECT concat_ws('/', pg_postmaster_start_time()::text, inet_server_port()::text, current_database()::text)`
	var a, b string
	if err := source.QueryRowContext(ctx, query).Scan(&a); err != nil {
		return false, err
	}
	err := target.QueryRowContext(ctx, query).Scan(&b)
	return a == b, err
}

func (postgresDialect) target(ctx context.Context, conn *sql.Conn) (*sql.Tx, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin copy: %w", err)
	}
	for _, setting := range []string{
		"SET LOCAL search_path = pg_catalog", "SET LOCAL standard_conforming_strings = on", "SET LOCAL client_encoding = 'UTF8'",
		// Waiting for a table someone else uses ends with an error.
		"SET LOCAL lock_timeout = '10s'",
	} {
		if _, err := tx.ExecContext(ctx, setting); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	}
	return tx, nil
}

func (postgresDialect) blockers(ctx context.Context, _, target Querier, _ copySet, _ string, replaced []Table) ([]string, error) {
	var blockers []string
	for _, table := range replaced {
		switch table.Kind {
		case "matview", "foreign", "partitioned":
			blockers = append(blockers, fmt.Sprintf("%s is a %s table or view in the target and is not replaced", table.Name, table.Kind))
			continue
		}
		var partition bool
		if err := target.QueryRowContext(ctx, `SELECT relispartition FROM pg_class WHERE oid = `+regclass, table.Schema, table.Name).Scan(&partition); err != nil {
			return nil, fmt.Errorf("inspect %s: %w", table.Name, err)
		}
		if partition {
			blockers = append(blockers, table.Name+" is a partition in the target and is not replaced")
		}
		triggers, err := textColumn(ctx, target, `SELECT tgname::text FROM pg_trigger WHERE tgrelid = `+regclass+` AND NOT tgisinternal ORDER BY tgname`, table.Schema, table.Name)
		if err != nil {
			return nil, fmt.Errorf("triggers of %s: %w", table.Name, err)
		}
		if len(triggers) > 0 {
			blockers = append(blockers, fmt.Sprintf("%s has triggers in the target that would be lost: %s", table.Name, strings.Join(triggers, ", ")))
		}
	}
	return blockers, nil
}

// drops never cascades: whatever else depends on a replaced object makes the
// statement, and with it the copy, fail.
func (d postgresDialect) drops(_ context.Context, _ Querier, replaced []Table) ([]string, error) {
	var views, tables []string
	for _, table := range replaced {
		if table.Kind == "view" {
			views = append(views, d.QuoteTable(table.Schema, table.Name))
		} else {
			tables = append(tables, d.QuoteTable(table.Schema, table.Name))
		}
	}
	var statements []string
	if len(views) > 0 {
		statements = append(statements, "DROP VIEW "+strings.Join(views, ", "))
	}
	if len(tables) > 0 {
		statements = append(statements, "DROP TABLE "+strings.Join(tables, ", "))
	}
	return statements, nil
}

// copySequences are the sequences a copy brings: all of a whole schema,
// otherwise those the defaults of the copied tables use.
func (d postgresDialect) copySequences(ctx context.Context, q Querier, set copySet) ([]pgSequence, error) {
	all, err := d.sequences(ctx, q, []string{set.schema})
	if err != nil || set.whole {
		return all, err
	}
	var used []string
	for _, info := range set.tables {
		found, err := textColumn(ctx, q, `SELECT DISTINCT s.relname::text FROM pg_attrdef a
			JOIN pg_depend d ON d.classid = 'pg_attrdef'::regclass AND d.objid = a.oid AND d.refclassid = 'pg_class'::regclass
			JOIN pg_class s ON s.oid = d.refobjid AND s.relkind = 'S'
			WHERE a.adrelid = `+regclass+` AND s.relnamespace = (SELECT relnamespace FROM pg_class WHERE oid = a.adrelid)`,
			info.Table.Schema, info.Table.Name)
		if err != nil {
			return nil, fmt.Errorf("sequences of %s: %w", info.Table.Name, err)
		}
		used = append(used, found...)
	}
	return slices.DeleteFunc(all, func(s pgSequence) bool { return !slices.Contains(used, s.name) }), nil
}

func (d postgresDialect) structure(ctx context.Context, q Querier, set copySet) ([]string, error) {
	var statements []string
	if set.schema != "public" {
		statements = append(statements, "CREATE SCHEMA IF NOT EXISTS "+d.QuoteIdent(set.schema))
	}
	sequences, err := d.copySequences(ctx, q, set)
	if err != nil {
		return nil, err
	}
	for _, sequence := range sequences {
		name := d.QuoteTable(sequence.schema, sequence.name)
		cycle := "NO CYCLE"
		if sequence.cycle {
			cycle = "CYCLE"
		}
		// Owned sequences left with their table; one still used elsewhere
		// refuses to go.
		statements = append(statements, "DROP SEQUENCE IF EXISTS "+name,
			fmt.Sprintf("CREATE SEQUENCE %s AS %s START WITH %d INCREMENT BY %d MINVALUE %d MAXVALUE %d CACHE %d %s",
				name, sequence.dataType, sequence.start, sequence.step, sequence.min, sequence.max, sequence.cache, cycle))
	}
	for _, info := range set.tables {
		ddl, err := d.tableDDL(ctx, q, info, false)
		if err != nil {
			return nil, err
		}
		statements = append(statements, ddl)
	}
	// Ownership of serial columns, so that dropping the table takes it along.
	for _, info := range set.tables {
		for _, sequence := range sequences {
			var column sql.NullString
			err := q.QueryRowContext(ctx, `SELECT max(a.attname::text) FROM pg_depend d
				JOIN pg_class s ON s.oid = d.objid JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
				WHERE d.classid = 'pg_class'::regclass AND d.refclassid = 'pg_class'::regclass AND d.deptype = 'a'
				  AND d.refobjid = `+regclass+` AND s.relname = $3::text`,
				info.Table.Schema, info.Table.Name, sequence.name).Scan(&column)
			if err != nil {
				return nil, fmt.Errorf("sequence of %s: %w", info.Table.Name, err)
			}
			if column.Valid {
				statements = append(statements, "ALTER SEQUENCE "+d.QuoteTable(sequence.schema, sequence.name)+
					" OWNED BY "+d.QuoteTable(info.Table.Schema, info.Table.Name)+"."+d.QuoteIdent(column.String))
			}
		}
	}
	return statements, nil
}

func (d postgresDialect) finish(ctx context.Context, q Querier, set copySet) ([]string, error) {
	// post lists identity counters, indexes and foreign keys; the sequences it
	// finds are limited to the copied ones here.
	statements, err := d.post(ctx, q, nil, set.tables)
	if err != nil {
		return nil, err
	}
	sequences, err := d.copySequences(ctx, q, set)
	if err != nil {
		return nil, err
	}
	for _, sequence := range sequences {
		if sequence.last.Valid {
			statements = append(statements, fmt.Sprintf("SELECT pg_catalog.setval(%s, %d, true)",
				quoteText(d.QuoteTable(sequence.schema, sequence.name)), sequence.last.Int64))
		}
	}
	views, err := d.views(ctx, q, set.views)
	if err != nil {
		return nil, err
	}
	return append(statements, views...), nil
}

func (postgresDialect) verify(context.Context, *sql.Tx, copySet) error { return nil }
