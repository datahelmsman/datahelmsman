package sqldb

import (
	"context"
	"fmt"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// questdbDialect serves QuestDB over its PostgreSQL wire protocol. Queries
// and quoting are PostgreSQL's, but QuestDB has no pg_catalog or
// information_schema to speak of: tables and columns come from its own
// tables() and table_columns() functions. There are no keys or indexes to
// show, no transactions to lock rows in and no foreign keys.
//
// It does not embed postgresDialect: that would also bring along the pg_dump
// style dumper, which relies on catalogs QuestDB lacks.
type questdbDialect struct{}

var pg = postgresDialect{}

func (questdbDialect) QuoteIdent(name string) string          { return pg.QuoteIdent(name) }
func (questdbDialect) QuoteTable(schema, table string) string { return pg.QuoteTable(schema, table) }
func (questdbDialect) CheckOptions() sqlcheck.Options         { return pg.CheckOptions() }
func (questdbDialect) Placeholder(n int) string               { return pg.Placeholder(n) }
func (questdbDialect) ColumnTypes() []string                  { return pg.ColumnTypes() }
func (questdbDialect) DefaultExpressions() []string           { return pg.DefaultExpressions() }
func (questdbDialect) ColumnDDL(column ColumnSpec, soleKey bool) (string, bool, error) {
	return pg.ColumnDDL(column, soleKey)
}

func (questdbDialect) Kind() string { return "questdb" }

func (questdbDialect) LockSuffix() string { return "" }

// Page uses QuestDB's LIMIT lower, upper: it has no OFFSET.
func (questdbDialect) Page(limit, offset int, _ bool) string {
	return fmt.Sprintf(" LIMIT %d, %d", offset, offset+limit)
}

// noReadOnlyTx marks that QuestDB has no read-only transactions.
func (questdbDialect) noReadOnlyTx() {}

func (questdbDialect) Schemas(context.Context, Querier) ([]string, error) {
	return []string{"public"}, nil
}

func (questdbDialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	if schema != "public" {
		return nil, fmt.Errorf("%w: schema %q", ErrNotFound, schema)
	}
	rows, err := q.QueryContext(ctx, `SELECT table_name FROM tables() ORDER BY table_name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []Table
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan table: %w", err)
		}
		tables = append(tables, Table{Schema: schema, Name: name, Kind: "table"})
	}
	return tables, rows.Err()
}

func (questdbDialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	rows, err := q.QueryContext(ctx, `SELECT "column", "type" FROM table_columns('`+strings.ReplaceAll(table.Name, `'`, `''`)+`')`)
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []Column
	for rows.Next() {
		column := Column{Nullable: true}
		if err := rows.Scan(&column.Name, &column.Type); err != nil {
			return nil, fmt.Errorf("scan column: %w", err)
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func (questdbDialect) Indexes(context.Context, Querier, Table) ([]Index, error) { return nil, nil }

func (questdbDialect) ForeignKeys(context.Context, Querier, Table) ([]ForeignKey, error) {
	return nil, nil
}

func (questdbDialect) Definition(ctx context.Context, q Querier, info TableInfo) (string, error) {
	var name, ddl string
	err := q.QueryRowContext(ctx, `SHOW CREATE TABLE `+(postgresDialect{}).QuoteIdent(info.Table.Name)).Scan(&ddl)
	if err != nil {
		return "", fmt.Errorf("definition of %s: %w", name, err)
	}
	return ddl, nil
}
