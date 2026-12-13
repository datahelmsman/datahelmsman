package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

func (mssqlDialect) begin(ctx context.Context, tx *sql.Tx) ([]string, error) {
	for _, setting := range []string{"SET CONCAT_NULL_YIELDS_NULL ON", "SET DATEFORMAT ymd"} {
		if _, err := tx.ExecContext(ctx, setting); err != nil {
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	}
	return []string{
		"-- SQL Server is read with READ COMMITTED: rows written during the dump may show up in some tables only.",
		"SET DATEFORMAT ymd;", "SET QUOTED_IDENTIFIER ON;", "SET ANSI_NULLS ON;",
	}, nil
}

func (mssqlDialect) end() []string { return nil }

func (mssqlDialect) skip(Table) string { return "" }

// mssqlUnsupported lists types that cannot be written back as text.
func mssqlUnsupported(column Column) bool {
	switch mssqlBase(column.Type) {
	case "timestamp", "sql_variant":
		return true
	}
	return strings.HasPrefix(column.Extra, "AS ")
}

func (mssqlDialect) dataColumns(info TableInfo) []Column {
	var columns []Column
	for _, column := range info.Columns {
		if !mssqlUnsupported(column) {
			columns = append(columns, column)
		}
	}
	return columns
}

// valueExpr makes the server print a T-SQL literal, so formats and escaping
// do not depend on the client.
func (d mssqlDialect) valueExpr(column Column) string {
	name := d.QuoteIdent(column.Name)
	quoted := func(inner string) string { return "'''' + " + inner + " + ''''" }
	switch mssqlBase(column.Type) {
	case "tinyint", "smallint", "int", "bigint", "decimal", "numeric":
		return "CAST(" + name + " AS varchar(80))"
	case "bit":
		return "CAST(" + name + " AS varchar(1))"
	case "money", "smallmoney":
		return "CONVERT(varchar(40), " + name + ", 2)"
	case "float", "real":
		return "CONVERT(varchar(40), " + name + ", 3)"
	case "date", "datetime", "datetime2", "smalldatetime":
		return quoted("CONVERT(varchar(40), " + name + ", 126)")
	case "time", "datetimeoffset":
		return quoted("CONVERT(varchar(40), " + name + ", 121)")
	case "uniqueidentifier":
		return quoted("CONVERT(varchar(36), " + name + ")")
	case "binary", "varbinary", "image":
		return "CONVERT(varchar(max), CONVERT(varbinary(max), " + name + "), 1)"
	case "geometry", "geography":
		kind := mssqlBase(column.Type)
		return "'" + kind + "::STGeomFromText(N''' + REPLACE(" + name + ".STAsText(), '''', '''''') + ''', ' + CAST(" + name + ".STSrid AS varchar(10)) + ')'"
	case "hierarchyid":
		return "'''' + REPLACE(CAST(" + name + " AS nvarchar(4000)), '''', '''''') + ''''"
	}
	return "'N''' + REPLACE(CAST(" + name + " AS nvarchar(max)), '''', '''''') + ''''"
}

func (d mssqlDialect) insertHead(info TableInfo, columns []Column) string {
	names := make([]string, len(columns))
	for index, column := range columns {
		names[index] = d.QuoteIdent(column.Name)
	}
	return "INSERT INTO " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " (" + strings.Join(names, ", ") + ") VALUES"
}

func hasIdentity(info TableInfo) bool {
	for _, column := range info.Columns {
		if strings.HasPrefix(column.Extra, "IDENTITY") {
			return true
		}
	}
	return false
}

// before and after wrap the rows of a table with identity columns, which can
// only be filled while IDENTITY_INSERT is on (for one table at a time).
func (d mssqlDialect) before(info TableInfo) []string {
	if hasIdentity(info) {
		return []string{"SET IDENTITY_INSERT " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " ON;"}
	}
	return nil
}

func (d mssqlDialect) after(info TableInfo) []string {
	if hasIdentity(info) {
		return []string{"SET IDENTITY_INSERT " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " OFF;"}
	}
	return nil
}

func (d mssqlDialect) pre(ctx context.Context, q Querier, schemas []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, schema := range schemas {
		if schema != "dbo" {
			statements = append(statements, fmt.Sprintf("IF SCHEMA_ID(N'%s') IS NULL EXEC(N'CREATE SCHEMA %s');",
				strings.ReplaceAll(schema, "'", "''"), strings.ReplaceAll(d.QuoteIdent(schema), "'", "''")))
		}
	}
	for _, info := range tables {
		for _, column := range info.Columns {
			if mssqlUnsupported(column) && !strings.HasPrefix(column.Extra, "AS ") {
				statements = append(statements, fmt.Sprintf("-- column %s.%s (%s) is not dumped: its values cannot be written as text",
					info.Table.Name, column.Name, column.Type))
			}
		}
		ddl, err := d.tableDDL(ctx, q, info)
		if err != nil {
			return nil, err
		}
		statements = append(statements, strings.TrimSuffix(ddl, "\n"))
	}
	return statements, nil
}

func (d mssqlDialect) post(ctx context.Context, q Querier, _ []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, info := range tables {
		if hasIdentity(info) {
			var last sql.NullString
			if err := q.QueryRowContext(ctx, `SELECT CAST(MAX(CAST(last_value AS bigint)) AS varchar(40)) FROM sys.identity_columns WHERE object_id = OBJECT_ID(@p1)`,
				d.object(info.Table)).Scan(&last); err != nil {
				return nil, fmt.Errorf("identity value of %s: %w", info.Table.Name, err)
			}
			if last.Valid {
				statements = append(statements, fmt.Sprintf("DBCC CHECKIDENT (N'%s', RESEED, %s) WITH NO_INFOMSGS;",
					strings.ReplaceAll(d.object(info.Table), "'", "''"), last.String))
			}
		}
	}
	for _, info := range tables {
		indexes, err := d.indexDDL(ctx, q, info.Table)
		if err != nil {
			return nil, err
		}
		for _, definition := range indexes {
			statements = append(statements, definition+";")
		}
	}
	for _, info := range tables {
		keys, err := d.foreignKeys(ctx, q, info.Table)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			statements = append(statements, d.fkStatement(info.Table, key)+";")
		}
	}
	return statements, nil
}

// views returns the views in creation order (object id), which puts a view
// after the views it selects from. CREATE VIEW must start its own batch, so
// it goes through EXEC and also works when the script runs as one batch.
func (d mssqlDialect) views(ctx context.Context, q Querier, views []Table) ([]string, error) {
	type entry struct {
		id        int64
		statement string
	}
	entries := make([]entry, 0, len(views))
	for _, view := range views {
		var id int64
		if err := q.QueryRowContext(ctx, `SELECT OBJECT_ID(@p1)`, d.object(view)).Scan(&id); err != nil {
			return nil, fmt.Errorf("view %s: %w", view.Name, err)
		}
		text, err := d.viewText(ctx, q, view)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry{id, "EXEC(N'" + strings.ReplaceAll(text, "'", "''") + "');"})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].id < entries[j].id })
	statements := make([]string, len(entries))
	for index, item := range entries {
		statements[index] = item.statement
	}
	return statements, nil
}
