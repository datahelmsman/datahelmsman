package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

func (sqliteDialect) begin(context.Context, *sql.Tx) ([]string, error) {
	return []string{"PRAGMA foreign_keys = OFF;", "BEGIN TRANSACTION;"}, nil
}

func (sqliteDialect) end() []string { return []string{"COMMIT;", "PRAGMA foreign_keys = ON;"} }

func (sqliteDialect) skip(Table) string { return "" }

func (sqliteDialect) dataColumns(info TableInfo) []Column { return info.Columns }

func (d sqliteDialect) valueExpr(column Column) string {
	return "quote(" + d.QuoteIdent(column.Name) + ")"
}

func (d sqliteDialect) insertHead(info TableInfo, columns []Column) string {
	names := make([]string, len(columns))
	for index, column := range columns {
		names[index] = d.QuoteIdent(column.Name)
	}
	return "INSERT INTO " + d.QuoteIdent(info.Table.Name) + " (" + strings.Join(names, ", ") + ") VALUES"
}

// pre returns the CREATE TABLE statements exactly as SQLite stored them.
func (d sqliteDialect) pre(ctx context.Context, q Querier, _ []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, info := range tables {
		var statement string
		if err := q.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, info.Table.Name).Scan(&statement); err != nil {
			return nil, fmt.Errorf("definition of %s: %w", info.Table.Name, err)
		}
		statements = append(statements, statement+";")
	}
	return statements, nil
}

// post returns indexes and triggers of the dumped tables and restores the
// AUTOINCREMENT counters.
func (d sqliteDialect) post(ctx context.Context, q Querier, _ []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, info := range tables {
		rows, err := q.QueryContext(ctx, `SELECT sql FROM sqlite_master WHERE tbl_name = ? AND type IN ('index', 'trigger') AND sql IS NOT NULL ORDER BY type, name`, info.Table.Name)
		if err != nil {
			return nil, fmt.Errorf("indexes of %s: %w", info.Table.Name, err)
		}
		for rows.Next() {
			var statement string
			if err := rows.Scan(&statement); err != nil {
				_ = rows.Close()
				return nil, err
			}
			statements = append(statements, statement+";")
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
		var counter sql.NullInt64
		err = q.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = ?`, info.Table.Name).Scan(&counter)
		switch {
		case err == nil && counter.Valid:
			statements = append(statements, fmt.Sprintf("DELETE FROM sqlite_sequence WHERE name = %s;", quoteText(info.Table.Name)),
				fmt.Sprintf("INSERT INTO sqlite_sequence (name, seq) VALUES (%s, %d);", quoteText(info.Table.Name), counter.Int64))
		case err == nil, err == sql.ErrNoRows:
		default:
			if !strings.Contains(err.Error(), "no such table") { // no AUTOINCREMENT table exists
				return nil, err
			}
		}
	}
	return statements, nil
}

func (d sqliteDialect) views(ctx context.Context, q Querier, views []Table) ([]string, error) {
	var statements []string
	for _, view := range views {
		var statement string
		if err := q.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'view' AND name = ?`, view.Name).Scan(&statement); err != nil {
			return nil, fmt.Errorf("definition of %s: %w", view.Name, err)
		}
		statements = append(statements, statement+";")
	}
	return statements, nil
}

// quoteText renders a string as an SQL literal.
func quoteText(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
