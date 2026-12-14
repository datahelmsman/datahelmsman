package sqldb

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// Export formats.
const (
	ExportCSV   = "csv"
	ExportJSON  = "json"
	ExportLines = "jsonl"
	ExportSQL   = "sql"
)

// ExportFormats lists the formats Export accepts, in display order.
var ExportFormats = []string{ExportCSV, ExportJSON, ExportLines, ExportSQL}

// Export streams every row that request selects (no paging) to w in the given
// format. Values are written whole, not shortened like in the grid.
func (d *DB) Export(ctx context.Context, schema, table string, request ReadRequest, format string, w io.Writer) error {
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return err
	}
	where, order, args, err := d.clauses(info, request)
	if err != nil {
		return err
	}
	from := d.dialect.QuoteTable(schema, table)
	if format == ExportSQL {
		return d.exportSQL(ctx, info, from+where+order, args, w)
	}
	var encode func(columns []Column) rowEncoder
	switch format {
	case ExportCSV:
		encode = newCSVEncoder(w)
	case ExportJSON:
		encode = newJSONEncoder(w, true)
	case ExportLines:
		encode = newJSONEncoder(w, false)
	default:
		return fmt.Errorf("%w: export format %q", ErrUnsupported, format)
	}
	return d.readOnly(ctx, func(q Querier) error {
		rows, err := q.QueryContext(ctx, "SELECT "+d.selectList(info)+" FROM "+from+where+order, args...)
		if err != nil {
			return filterError(err)
		}
		defer func() { _ = rows.Close() }()
		out := encode(info.Columns)
		values := make([]any, len(info.Columns))
		pointers := make([]any, len(values))
		for index := range values {
			pointers[index] = &values[index]
		}
		for rows.Next() {
			if err := rows.Scan(pointers...); err != nil {
				return fmt.Errorf("scan row: %w", err)
			}
			if err := out.row(values); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return filterError(err)
		}
		return out.close()
	})
}

// exportSQL writes INSERT statements. It reuses the dump's value quoting, which
// the server does, and runs in a dump-style transaction.
func (d *DB) exportSQL(ctx context.Context, info TableInfo, source string, args []any, w io.Writer) error {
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
	tx, err := handle.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("begin export: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	opening, err := dump.begin(ctx, tx)
	if err != nil {
		return err
	}
	columns := dump.dataColumns(info)
	if len(columns) == 0 {
		return fmt.Errorf("%w: nothing to export", ErrUnsupported)
	}
	exprs := make([]string, len(columns))
	for index, column := range columns {
		exprs[index] = dump.valueExpr(column)
	}
	out := &dumpWriter{w: w}
	out.statements(opening)
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(exprs, ", ")+" FROM "+source, args...)
	if err != nil {
		return filterError(err)
	}
	defer func() { _ = rows.Close() }()
	head := dump.insertHead(info, columns)
	values := make([]sql.NullString, len(columns))
	pointers := make([]any, len(columns))
	for index := range values {
		pointers[index] = &values[index]
	}
	inBatch := 0
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return fmt.Errorf("scan row: %w", err)
		}
		literals := make([]string, len(values))
		for index, value := range values {
			literals[index] = "NULL"
			if value.Valid {
				literals[index] = value.String
			}
		}
		if inBatch == 0 {
			out.raw(head + "\n")
		} else {
			out.raw(",\n")
		}
		out.raw("(" + strings.Join(literals, ", ") + ")")
		if inBatch++; inBatch == dumpBatchRows {
			out.raw(";\n")
			inBatch = 0
		}
		if out.err != nil {
			return out.err
		}
	}
	if err := rows.Err(); err != nil {
		return filterError(err)
	}
	if inBatch > 0 {
		out.raw(";\n")
	}
	out.statements(dump.end())
	return out.err
}

// rowEncoder writes rows of one export.
type rowEncoder interface {
	row(values []any) error
	close() error
}

func newCSVEncoder(w io.Writer) func([]Column) rowEncoder {
	return func(columns []Column) rowEncoder {
		writer := csv.NewWriter(w)
		header := make([]string, len(columns))
		for index, column := range columns {
			header[index] = column.Name
		}
		_ = writer.Write(header)
		return &csvEncoder{w: writer}
	}
}

type csvEncoder struct{ w *csv.Writer }

func (c *csvEncoder) row(values []any) error {
	record := make([]string, len(values))
	for index, value := range values {
		if value == nil {
			continue // NULL is an empty field
		}
		record[index] = exportText(value)
	}
	if err := c.w.Write(record); err != nil {
		return err
	}
	return nil
}

func (c *csvEncoder) close() error {
	c.w.Flush()
	return c.w.Error()
}

func newJSONEncoder(w io.Writer, array bool) func([]Column) rowEncoder {
	return func(columns []Column) rowEncoder {
		names := make([][]byte, len(columns))
		for index, column := range columns {
			names[index], _ = json.Marshal(column.Name)
		}
		encoder := &jsonEncoder{w: w, names: names, array: array}
		if array {
			_, encoder.err = io.WriteString(w, "[")
		}
		return encoder
	}
}

type jsonEncoder struct {
	w     io.Writer
	names [][]byte
	array bool
	count int
	err   error
}

func (j *jsonEncoder) row(values []any) error {
	if j.err != nil {
		return j.err
	}
	var line []byte
	switch {
	case j.array && j.count > 0:
		line = append(line, ",\n "...)
	case j.array:
		line = append(line, "\n "...)
	}
	line = append(line, '{')
	for index, value := range values {
		if index > 0 {
			line = append(line, ',')
		}
		encoded, err := json.Marshal(jsonValue(value))
		if err != nil {
			return err
		}
		line = append(line, j.names[index]...)
		line = append(line, ':')
		line = append(line, encoded...)
	}
	line = append(line, '}')
	if !j.array {
		line = append(line, '\n')
	}
	j.count++
	_, j.err = j.w.Write(line)
	return j.err
}

func (j *jsonEncoder) close() error {
	if j.err == nil && j.array {
		end := "]\n"
		if j.count > 0 {
			end = "\n]\n"
		}
		_, j.err = io.WriteString(j.w, end)
	}
	return j.err
}

// jsonValue keeps numbers, booleans and NULL as JSON types; everything else is
// text, so no precision is lost.
func jsonValue(value any) any {
	switch v := value.(type) {
	case nil, bool, int64, int32, int, float32:
		return v
	case float64:
		if v != v || v > 1.7976931348623157e308 || v < -1.7976931348623157e308 {
			return fmt.Sprint(v) // NaN and Inf have no JSON form
		}
		return v
	}
	return exportText(value)
}

// exportText is the full text of a driver value.
func exportText(value any) string {
	switch v := value.(type) {
	case []byte:
		if utf8.Valid(v) && !strings.ContainsRune(string(v), 0) {
			return string(v)
		}
		return "0x" + hex.EncodeToString(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(v)
	}
}

// ExportQuery streams the result of one read-only statement, such as a
// console query, as CSV or JSON. SQL INSERTs need a table and are not offered.
func (d *DB) ExportQuery(ctx context.Context, text, format string, w io.Writer) error {
	var encode func(columns []Column) rowEncoder
	switch format {
	case ExportCSV:
		encode = newCSVEncoder(w)
	case ExportJSON:
		encode = newJSONEncoder(w, true)
	case ExportLines:
		encode = newJSONEncoder(w, false)
	default:
		return fmt.Errorf("%w: export format %q", ErrUnsupported, format)
	}
	statements, err := sqlcheck.Split(text, d.dialect.CheckOptions())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadSQL, err)
	}
	if len(statements) != 1 {
		return fmt.Errorf("%w: export needs exactly one statement", ErrBadSQL)
	}
	statement := statements[0]
	if !statement.Kind.ReadOnly() {
		return fmt.Errorf("%w: only statements that read can be exported", ErrForbidden)
	}
	if reason := d.restricted(statement); reason != "" {
		return fmt.Errorf("%w: %s", ErrForbidden, reason)
	}
	return d.readOnly(ctx, func(q Querier) error {
		rows, err := q.QueryContext(ctx, statement.Text)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrBadSQL, err)
		}
		defer func() { _ = rows.Close() }()
		names, err := rows.Columns()
		if err != nil {
			return err
		}
		columns := make([]Column, len(names))
		for index, name := range names {
			columns[index] = Column{Name: name}
		}
		out := encode(columns)
		values := make([]any, len(names))
		pointers := make([]any, len(values))
		for index := range values {
			pointers[index] = &values[index]
		}
		for rows.Next() {
			if err := rows.Scan(pointers...); err != nil {
				return fmt.Errorf("scan row: %w", err)
			}
			if err := out.row(values); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return out.close()
	})
}

// SelectSQL renders the statement Read runs for a page, as text a person can
// run elsewhere: Match values are written in as string literals. It is not
// used to execute anything.
func (d *DB) SelectSQL(ctx context.Context, schema, table string, request ReadRequest) (string, error) {
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return "", err
	}
	request.Limit = max(request.Limit, 1)
	var literals []string
	for _, match := range request.Match {
		column, ok := info.column(match.Column)
		if !ok {
			return "", fmt.Errorf("%w: unknown column %q", ErrBadFilter, match.Column)
		}
		text := strings.ReplaceAll(match.Value, "'", "''")
		if kind := d.dialect.Kind(); kind == "mysql" || kind == "mariadb" {
			text = strings.ReplaceAll(match.Value, `\`, `\\`)
			text = strings.ReplaceAll(text, "'", "''")
		}
		literals = append(literals, d.dialect.QuoteIdent(column.Name)+" = '"+text+"'")
	}
	request.Match = nil
	where, order, _, err := d.clauses(info, request)
	if err != nil {
		return "", err
	}
	if len(literals) > 0 {
		joined := strings.Join(literals, " AND ")
		if where == "" {
			where = " WHERE " + joined
		} else {
			where = " WHERE " + joined + " AND " + strings.TrimPrefix(where, " WHERE ")
		}
	}
	return "SELECT * FROM " + d.dialect.QuoteTable(schema, table) + where + order + d.dialect.Page(request.Limit, max(request.Offset, 0), order != ""), nil
}
