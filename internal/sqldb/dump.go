package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"
)

// dumpBatchRows is the number of rows per INSERT statement.
const dumpBatchRows = 500

// dumpBatchBytes ends a statement early when its rows are large.
const dumpBatchBytes = 1 << 20

// DumpRequest selects what to dump.
type DumpRequest struct {
	// Schema limits the dump to one schema; empty dumps all of them.
	Schema string
	// Table limits the dump to one table or view (requires Schema).
	Table string
	// SchemaOnly omits the rows; DataOnly omits the structure.
	SchemaOnly, DataOnly bool
	// Name labels the dump in its header comment.
	Name string
}

// dumper is what an engine contributes to a dump. Values are quoted by the
// server (quote(), quote_nullable()), so no client-side formatting of dates,
// floats or binary data can go wrong.
type dumper interface {
	// begin returns the statements opening the script and prepares the
	// session of tx for an exact, locale-independent read.
	begin(ctx context.Context, tx *sql.Tx) ([]string, error)
	end() []string
	// pre returns what must exist before data: schemas, sequences, tables.
	pre(ctx context.Context, q Querier, schemas []string, tables []TableInfo) ([]string, error)
	// dataColumns are the columns whose values are dumped.
	dataColumns(info TableInfo) []Column
	// valueExpr is the SELECT expression that yields column as a SQL literal.
	valueExpr(column Column) string
	insertHead(info TableInfo, columns []Column) string
	// post returns what follows the data: indexes, foreign keys, counters.
	post(ctx context.Context, q Querier, schemas []string, tables []TableInfo) ([]string, error)
	// views returns the CREATE statements of views, dependencies first.
	views(ctx context.Context, q Querier, views []Table) ([]string, error)
	// skip returns a reason when the table kind cannot be dumped.
	skip(table Table) string
}

// Dump writes a SQL script that recreates the selected structure and data.
// It reads inside one read-only transaction, so the script is consistent,
// and streams: memory use does not depend on the table sizes.
func (d *DB) Dump(ctx context.Context, w io.Writer, request DumpRequest) error {
	dump, ok := d.dialect.(dumper)
	if !ok {
		return ErrUnsupported
	}
	handle := d.sql
	if d.read != nil {
		handle = d.read
	}
	options := d.readOnlyTx(dumpIsolation(d.dialect))
	if d.dialect.Kind() == "sqlite" {
		options.ReadOnly = false
	}
	tx, done, err := ownTx(ctx, handle, options)
	if err != nil {
		return fmt.Errorf("begin dump: %w", err)
	}
	defer done()

	// First, as it fixes how names and values are printed from here on.
	opening, err := dump.begin(ctx, tx)
	if err != nil {
		return err
	}
	schemas, err := d.dialect.Schemas(ctx, tx)
	if err != nil {
		return err
	}
	if request.Schema != "" {
		if !contains(schemas, request.Schema) {
			return fmt.Errorf("%w: schema %q", ErrNotFound, request.Schema)
		}
		schemas = []string{request.Schema}
	}
	var infos []TableInfo
	var views []Table
	var skipped []string
	for _, schema := range schemas {
		tables, err := d.dialect.Tables(ctx, tx, schema)
		if err != nil {
			return err
		}
		matched := request.Table == ""
		for _, table := range tables {
			if request.Table != "" && table.Name != request.Table {
				continue
			}
			matched = true
			if reason := dump.skip(table); reason != "" {
				skipped = append(skipped, fmt.Sprintf("-- skipped %s.%s: %s", schema, table.Name, reason))
				continue
			}
			if table.View {
				views = append(views, table)
				continue
			}
			columns, err := d.dialect.Columns(ctx, tx, table)
			if err != nil {
				return err
			}
			infos = append(infos, TableInfo{Table: table, Columns: columns})
		}
		if !matched {
			return fmt.Errorf("%w: table %q", ErrNotFound, request.Table)
		}
	}

	out := &dumpWriter{w: w}
	out.line("-- DataHelmsman SQL dump")
	if request.Name != "" {
		out.line("-- Source: " + strings.NewReplacer("\n", " ", "\r", " ").Replace(request.Name))
	}
	out.line("-- Engine: " + d.dialect.Kind() + "   Created: " + time.Now().UTC().Format(time.RFC3339))
	out.line("-- Not included: triggers, procedures, grants, extensions, comments, partitioned and foreign tables.")
	for _, note := range skipped {
		out.line(note)
	}
	out.line("")
	out.statements(opening)
	if !request.DataOnly {
		statements, err := dump.pre(ctx, tx, schemas, infos)
		if err != nil {
			return err
		}
		out.statements(statements)
	}
	if !request.SchemaOnly {
		framed, _ := dump.(interface {
			before(TableInfo) []string
			after(TableInfo) []string
		})
		for _, info := range infos {
			if framed != nil {
				out.statements(framed.before(info))
			}
			if err := d.dumpRows(ctx, tx, dump, info, func(statement string, _ int) error {
				out.line(statement)
				return out.err
			}); err != nil {
				return err
			}
			if framed != nil {
				out.statements(framed.after(info))
			}
		}
	}
	if !request.DataOnly {
		statements, err := dump.post(ctx, tx, schemas, infos)
		if err != nil {
			return err
		}
		out.statements(statements)
		statements, err = dump.views(ctx, tx, views)
		if err != nil {
			return err
		}
		out.statements(statements)
	}
	out.statements(dump.end())
	return out.err
}

func dumpIsolation(dialect Dialect) sql.IsolationLevel {
	if dialect.Kind() == "postgres" {
		return sql.LevelRepeatableRead
	}
	return sql.LevelDefault
}

// dumpRows reads the rows of one table and hands them to emit as batched INSERT
// statements, with the number of rows of each.
func (d *DB) dumpRows(ctx context.Context, tx *sql.Tx, dump dumper, info TableInfo, emit func(statement string, rows int) error) error {
	columns := dump.dataColumns(info)
	if len(columns) == 0 {
		return nil
	}
	exprs := make([]string, len(columns))
	for index, column := range columns {
		exprs[index] = dump.valueExpr(column)
	}
	query := "SELECT " + strings.Join(exprs, ", ") + " FROM " + d.dialect.QuoteTable(info.Table.Schema, info.Table.Name)
	if key := info.PrimaryKey(); len(key) > 0 {
		order := make([]string, len(key))
		for index, column := range key {
			order[index] = d.dialect.QuoteIdent(column.Name)
		}
		query += " ORDER BY " + strings.Join(order, ", ")
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("dump %s: %w", info.Table.Name, err)
	}
	defer func() { _ = rows.Close() }()

	into := info
	if info.into != "" {
		into.Table.Schema = info.into
	}
	head := dump.insertHead(into, columns)
	values := make([]sql.NullString, len(columns))
	pointers := make([]any, len(columns))
	for index := range values {
		pointers[index] = &values[index]
	}
	var statement strings.Builder
	inBatch := 0
	flush := func() error {
		if inBatch == 0 {
			return nil
		}
		statement.WriteString(";")
		err := emit(statement.String(), inBatch)
		statement.Reset()
		inBatch = 0
		return err
	}
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return fmt.Errorf("dump %s: %w", info.Table.Name, err)
		}
		literals := make([]string, len(values))
		for index, value := range values {
			literals[index] = "NULL"
			if value.Valid {
				literals[index] = value.String
			}
		}
		if inBatch == 0 {
			statement.WriteString(head + "\n")
		} else {
			statement.WriteString(",\n")
		}
		statement.WriteString("(" + strings.Join(literals, ", ") + ")")
		inBatch++
		if inBatch == dumpBatchRows || statement.Len() >= dumpBatchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("dump %s: %w", info.Table.Name, err)
	}
	return flush()
}

// dumpWriter remembers the first write error, so callers can write freely
// and check once.
type dumpWriter struct {
	w   io.Writer
	err error
}

func (d *dumpWriter) raw(text string) {
	if d.err == nil {
		_, d.err = io.WriteString(d.w, text)
	}
}

func (d *dumpWriter) line(text string) { d.raw(text + "\n") }

func (d *dumpWriter) statements(list []string) {
	for _, statement := range list {
		d.raw(statement + "\n")
	}
}
