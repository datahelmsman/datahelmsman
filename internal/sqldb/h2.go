package sqldb

import (
	"context"
	"fmt"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// h2Dialect serves the H2 database through its PostgreSQL server mode
// (`-pg`). Queries and quoting are PostgreSQL's, but H2's pg_catalog is too
// thin to read structure from, so tables and columns come from its
// INFORMATION_SCHEMA. Foreign keys, indexes beyond the primary key and a
// dump are not offered.
type h2Dialect struct{}

func (h2Dialect) QuoteIdent(name string) string          { return pg.QuoteIdent(name) }
func (h2Dialect) QuoteTable(schema, table string) string { return pg.QuoteTable(schema, table) }
func (h2Dialect) CheckOptions() sqlcheck.Options         { return pg.CheckOptions() }
func (h2Dialect) Placeholder(n int) string               { return pg.Placeholder(n) }
func (h2Dialect) ColumnTypes() []string                  { return pg.ColumnTypes() }
func (h2Dialect) DefaultExpressions() []string           { return pg.DefaultExpressions() }
func (h2Dialect) ColumnDDL(column ColumnSpec, soleKey bool) (string, bool, error) {
	return pg.ColumnDDL(column, soleKey)
}
func (h2Dialect) Kind() string       { return "h2" }
func (h2Dialect) LockSuffix() string { return "" }
func (h2Dialect) Page(limit, offset int, _ bool) string {
	return fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
}

// noReadOnlyTx marks that H2's pg server has no read-only transactions.
func (h2Dialect) noReadOnlyTx() {}

func (h2Dialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT schema_name FROM information_schema.schemata WHERE schema_name <> 'INFORMATION_SCHEMA' ORDER BY schema_name`)
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var schemas []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan schema: %w", err)
		}
		schemas = append(schemas, name)
	}
	return schemas, rows.Err()
}

func (h2Dialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	rows, err := q.QueryContext(ctx, `SELECT table_name, table_type FROM information_schema.tables WHERE table_schema = $1 ORDER BY table_name`, schema)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []Table
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return nil, fmt.Errorf("scan table: %w", err)
		}
		tables = append(tables, Table{Schema: schema, Name: name, Kind: "table", View: kind == "VIEW"})
	}
	return tables, rows.Err()
}

func (h2Dialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	rows, err := q.QueryContext(ctx, `SELECT column_name, data_type, is_nullable, column_default
		FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 ORDER BY ordinal_position`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	var columns []Column
	for rows.Next() {
		var column Column
		var nullable string
		var def *string
		if err := rows.Scan(&column.Name, &column.Type, &nullable, &def); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan column: %w", err)
		}
		column.Nullable, column.Default = nullable == "YES", def
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	keys, err := q.QueryContext(ctx, `SELECT k.column_name, k.ordinal_position FROM information_schema.table_constraints c
		JOIN information_schema.key_column_usage k ON k.constraint_schema = c.constraint_schema AND k.constraint_name = c.constraint_name AND k.table_schema = c.table_schema AND k.table_name = c.table_name
		WHERE c.constraint_type = 'PRIMARY KEY' AND c.table_schema = $1 AND c.table_name = $2`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("primary key: %w", err)
	}
	defer func() { _ = keys.Close() }()
	for keys.Next() {
		var name string
		var position int
		if err := keys.Scan(&name, &position); err != nil {
			return nil, fmt.Errorf("scan key: %w", err)
		}
		for i := range columns {
			if columns[i].Name == name {
				columns[i].PK = position
			}
		}
	}
	return columns, keys.Err()
}

func (h2Dialect) Indexes(context.Context, Querier, Table) ([]Index, error) { return nil, nil }

func (h2Dialect) ForeignKeys(context.Context, Querier, Table) ([]ForeignKey, error) {
	return nil, nil
}

// Definition is rebuilt from the structure.
func (d h2Dialect) Definition(_ context.Context, _ Querier, info TableInfo) (string, error) {
	lines := make([]string, 0, len(info.Columns)+1)
	var key []string
	for _, column := range info.Columns {
		line := "  " + d.QuoteIdent(column.Name) + " " + column.Type
		if column.Default != nil {
			line += " DEFAULT " + *column.Default
		}
		if !column.Nullable {
			line += " NOT NULL"
		}
		lines = append(lines, line)
		if column.PK > 0 {
			key = append(key, d.QuoteIdent(column.Name))
		}
	}
	if len(key) > 0 {
		lines = append(lines, "  PRIMARY KEY ("+strings.Join(key, ", ")+")")
	}
	return "CREATE TABLE " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " (\n" + strings.Join(lines, ",\n") + "\n);", nil
}
