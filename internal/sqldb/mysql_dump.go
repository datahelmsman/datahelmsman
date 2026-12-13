package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

func (mysqlDialect) begin(ctx context.Context, tx *sql.Tx) ([]string, error) {
	// Values are printed in UTC, so TIMESTAMP columns survive a restore on a
	// server with another time zone.
	for _, setting := range []string{"SET SESSION time_zone = '+00:00'", "SET SESSION sql_mode = ''"} {
		if _, err := tx.ExecContext(ctx, setting); err != nil {
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	}
	return []string{
		"SET NAMES utf8mb4;", "SET time_zone = '+00:00';", "SET sql_mode = 'NO_AUTO_VALUE_ON_ZERO';",
		"SET FOREIGN_KEY_CHECKS = 0;", "SET UNIQUE_CHECKS = 0;",
	}, nil
}

func (mysqlDialect) end() []string {
	return []string{"SET FOREIGN_KEY_CHECKS = 1;", "SET UNIQUE_CHECKS = 1;"}
}

func (mysqlDialect) skip(Table) string { return "" }

func isMySQLGenerated(column Column) bool {
	return strings.Contains(column.Extra, "VIRTUAL GENERATED") || strings.Contains(column.Extra, "STORED GENERATED")
}

func (mysqlDialect) dataColumns(info TableInfo) []Column {
	var columns []Column
	for _, column := range info.Columns {
		if !isMySQLGenerated(column) {
			columns = append(columns, column)
		}
	}
	return columns
}

// valueExpr makes the server print the literal: QUOTE() escapes text exactly,
// binary data goes out as hex, BIT as a bit string.
func (d mysqlDialect) valueExpr(column Column) string {
	name := d.QuoteIdent(column.Name)
	lower := strings.ToLower(column.Type)
	base := strings.Fields(strings.SplitN(lower, "(", 2)[0] + " ")[0]
	switch base {
	case "blob", "tinyblob", "mediumblob", "longblob", "binary", "varbinary", "geometry", "point", "linestring", "polygon",
		"multipoint", "multilinestring", "multipolygon", "geometrycollection":
		return "CONCAT('X''', HEX(" + name + "), '''')"
	case "bit":
		return "CONCAT('b''', BIN(" + name + " + 0), '''')"
	}
	return "QUOTE(" + name + ")"
}

func (d mysqlDialect) insertHead(info TableInfo, columns []Column) string {
	names := make([]string, len(columns))
	for index, column := range columns {
		names[index] = d.QuoteIdent(column.Name)
	}
	return "INSERT INTO " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " (" + strings.Join(names, ", ") + ") VALUES"
}

// pre creates the databases and tables from SHOW CREATE TABLE. Foreign key
// checks are off while the script runs, so tables need no particular order.
func (d mysqlDialect) pre(ctx context.Context, q Querier, schemas []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, schema := range schemas {
		statements = append(statements, "CREATE DATABASE IF NOT EXISTS "+d.QuoteIdent(schema)+" CHARACTER SET utf8mb4;")
	}
	current := ""
	for _, info := range tables {
		if info.Table.Schema != current {
			current = info.Table.Schema
			statements = append(statements, "USE "+d.QuoteIdent(current)+";")
		}
		var name, ddl string
		if err := q.QueryRowContext(ctx, "SHOW CREATE TABLE "+d.QuoteTable(info.Table.Schema, info.Table.Name)).Scan(&name, &ddl); err != nil {
			return nil, fmt.Errorf("show create table %s: %w", info.Table.Name, err)
		}
		statements = append(statements, ddl+";")
	}
	return statements, nil
}

// post has nothing to add: SHOW CREATE TABLE already holds indexes, foreign
// keys and the AUTO_INCREMENT counter.
func (mysqlDialect) post(context.Context, Querier, []string, []TableInfo) ([]string, error) {
	return nil, nil
}

// views orders views so that one comes after the views it reads from.
func (d mysqlDialect) views(ctx context.Context, q Querier, views []Table) ([]string, error) {
	type entry struct {
		table      Table
		definition string
	}
	pending := make([]entry, 0, len(views))
	for _, view := range views {
		ddl, err := d.viewDDL(ctx, q, view)
		if err != nil {
			return nil, err
		}
		pending = append(pending, entry{view, ddl})
	}
	var statements []string
	current := ""
	placed := map[string]bool{}
	for len(pending) > 0 {
		progress := false
		var rest []entry
		for _, item := range pending {
			ready := true
			for _, other := range pending {
				if other.table != item.table && other.table.Schema == item.table.Schema &&
					strings.Contains(item.definition, d.QuoteIdent(other.table.Name)) && !placed[other.table.Schema+"\x00"+other.table.Name] {
					ready = false
					break
				}
			}
			if !ready {
				rest = append(rest, item)
				continue
			}
			progress = true
			if item.table.Schema != current {
				current = item.table.Schema
				statements = append(statements, "USE "+d.QuoteIdent(current)+";")
			}
			statements = append(statements, strings.TrimSuffix(item.definition, "\n"))
			placed[item.table.Schema+"\x00"+item.table.Name] = true
		}
		if !progress { // circular or unrecognised: emit the rest as it is
			for _, item := range rest {
				statements = append(statements, strings.TrimSuffix(item.definition, "\n"))
			}
			break
		}
		pending = rest
	}
	return statements, nil
}
