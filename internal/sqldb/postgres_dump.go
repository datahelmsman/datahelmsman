package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

func (postgresDialect) begin(ctx context.Context, tx *sql.Tx) ([]string, error) {
	// Fix the formats the server uses to print values, so the dump does not
	// depend on the role's or database's settings.
	for _, setting := range []string{
		"SET LOCAL DateStyle = 'ISO, MDY'", "SET LOCAL TimeZone = 'UTC'", "SET LOCAL extra_float_digits = 3",
		"SET LOCAL IntervalStyle = 'iso_8601'", "SET LOCAL bytea_output = 'hex'",
		// Definitions then name every schema, whoever runs the script.
		"SET LOCAL search_path = pg_catalog",
	} {
		if _, err := tx.ExecContext(ctx, setting); err != nil {
			return nil, fmt.Errorf("%s: %w", setting, err)
		}
	}
	return []string{"SET client_encoding = 'UTF8';", "SET standard_conforming_strings = on;", "BEGIN;"}, nil
}

func (postgresDialect) end() []string { return []string{"COMMIT;"} }

func (postgresDialect) skip(table Table) string {
	switch table.Kind {
	case "matview":
		return "materialized views are not dumped"
	case "foreign":
		return "foreign tables are not dumped"
	case "partitioned":
		return "partitioned tables are not dumped (their partitions are dumped as plain tables)"
	}
	return ""
}

func isGenerated(column Column) bool { return strings.HasPrefix(column.Extra, "GENERATED ALWAYS AS (") }

func (postgresDialect) dataColumns(info TableInfo) []Column {
	var columns []Column
	for _, column := range info.Columns {
		if !isGenerated(column) {
			columns = append(columns, column)
		}
	}
	return columns
}

func (d postgresDialect) valueExpr(column Column) string {
	return "quote_nullable(" + d.QuoteIdent(column.Name) + "::text)"
}

func (d postgresDialect) insertHead(info TableInfo, columns []Column) string {
	names := make([]string, len(columns))
	always := false
	for index, column := range columns {
		names[index] = d.QuoteIdent(column.Name)
		always = always || column.Extra == "GENERATED ALWAYS AS IDENTITY"
	}
	head := "INSERT INTO " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " (" + strings.Join(names, ", ") + ")"
	if always {
		head += " OVERRIDING SYSTEM VALUE"
	}
	return head + " VALUES"
}

type pgSequence struct {
	schema, name, dataType string
	start, min, max, step  int64
	cycle                  bool
	cache                  int64
	last                   sql.NullInt64
}

// sequences lists the standalone sequences of the schemas: those behind
// serial columns, not the internal ones of identity columns, which the
// column definition recreates.
func (d postgresDialect) sequences(ctx context.Context, q Querier, schemas []string) ([]pgSequence, error) {
	var list []pgSequence
	for _, schema := range schemas {
		rows, err := q.QueryContext(ctx, `SELECT s.sequencename, s.data_type::text, s.start_value, s.min_value, s.max_value,
				s.increment_by, s.cycle, s.cache_size, s.last_value
			FROM pg_sequences s
			WHERE s.schemaname = $1 AND NOT EXISTS (
				SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.deptype = 'i'
				  AND d.objid = format('%I.%I', s.schemaname, s.sequencename)::regclass)
			ORDER BY s.sequencename`, schema)
		if err != nil {
			return nil, fmt.Errorf("sequences: %w", err)
		}
		for rows.Next() {
			sequence := pgSequence{schema: schema}
			if err := rows.Scan(&sequence.name, &sequence.dataType, &sequence.start, &sequence.min, &sequence.max, &sequence.step,
				&sequence.cycle, &sequence.cache, &sequence.last); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan sequence: %w", err)
			}
			list = append(list, sequence)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (d postgresDialect) pre(ctx context.Context, q Querier, schemas []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, schema := range schemas {
		if schema != "public" {
			statements = append(statements, "CREATE SCHEMA IF NOT EXISTS "+d.QuoteIdent(schema)+";")
		}
	}
	sequences, err := d.sequences(ctx, q, schemas)
	if err != nil {
		return nil, err
	}
	for _, sequence := range sequences {
		cycle := "NO CYCLE"
		if sequence.cycle {
			cycle = "CYCLE"
		}
		statements = append(statements, fmt.Sprintf("CREATE SEQUENCE %s AS %s START WITH %d INCREMENT BY %d MINVALUE %d MAXVALUE %d CACHE %d %s;",
			d.QuoteTable(sequence.schema, sequence.name), sequence.dataType, sequence.start, sequence.step, sequence.min, sequence.max, sequence.cache, cycle))
	}
	for _, info := range tables {
		ddl, err := d.tableDDL(ctx, q, info, false)
		if err != nil {
			return nil, err
		}
		statements = append(statements, strings.TrimSuffix(ddl, "\n"))
	}
	return statements, nil
}

func (d postgresDialect) post(ctx context.Context, q Querier, schemas []string, tables []TableInfo) ([]string, error) {
	var statements []string
	for _, info := range tables {
		table := d.QuoteTable(info.Table.Schema, info.Table.Name)
		for _, column := range info.Columns {
			if strings.HasSuffix(column.Extra, "AS IDENTITY") {
				name := d.QuoteIdent(column.Name)
				statements = append(statements, fmt.Sprintf(
					"SELECT pg_catalog.setval(pg_get_serial_sequence(%s, %s), COALESCE((SELECT MAX(%s) FROM %s), 1), (SELECT MAX(%s) IS NOT NULL FROM %s));",
					quoteText(table), quoteText(column.Name), name, table, name, table))
			}
		}
	}
	sequences, err := d.sequences(ctx, q, schemas)
	if err != nil {
		return nil, err
	}
	for _, sequence := range sequences {
		if sequence.last.Valid {
			statements = append(statements, fmt.Sprintf("SELECT pg_catalog.setval(%s, %d, true);", quoteText(d.QuoteTable(sequence.schema, sequence.name)), sequence.last.Int64))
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
		keys, err := d.ForeignKeys(ctx, q, info.Table)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			statements = append(statements, fmt.Sprintf("ALTER TABLE ONLY %s ADD CONSTRAINT %s %s;", d.QuoteTable(info.Table.Schema, info.Table.Name), d.QuoteIdent(key.Name), key.Definition))
		}
	}
	return statements, nil
}

// views returns the views in creation order (object id), which puts a view
// after the views it selects from.
func (d postgresDialect) views(ctx context.Context, q Querier, views []Table) ([]string, error) {
	type entry struct {
		oid       uint32
		statement string
	}
	entries := make([]entry, 0, len(views))
	for _, view := range views {
		var oid uint32
		if err := q.QueryRowContext(ctx, `SELECT `+regclass+`::oid`, view.Schema, view.Name).Scan(&oid); err != nil {
			return nil, fmt.Errorf("view %s: %w", view.Name, err)
		}
		ddl, err := d.viewDDL(ctx, q, view)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry{oid, strings.TrimSuffix(strings.TrimSpace(ddl), ";") + ";"})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].oid < entries[j].oid })
	statements := make([]string, len(entries))
	for index, e := range entries {
		statements[index] = e.statement
	}
	return statements, nil
}
