package sqldb

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MaxImportRows bounds one CSV import.
const MaxImportRows = 200_000

// ImportOptions control a CSV import.
type ImportOptions struct {
	// Delimiter separates fields; zero means a comma.
	Delimiter rune
	// EmptyAsNull stores empty fields as NULL instead of an empty string.
	EmptyAsNull bool
	// DryRun checks everything the server would check, then rolls back.
	DryRun bool
}

// ImportResult reports an import.
type ImportResult struct {
	// Rows is the number of rows inserted, or that would be on a dry run.
	Rows   int
	DryRun bool
}

// ImportCSV inserts the rows of a CSV file with a header line into a table.
// Header names must be column names of the table (the case may differ); columns
// the file does not mention take their defaults. The import is one
// transaction: the first bad row cancels all of it. Values travel as
// parameters and are converted by the server, as in the record editor.
func (d *DB) ImportCSV(ctx context.Context, schema, table string, input io.Reader, options ImportOptions) (ImportResult, error) {
	if !d.transactional() {
		return ImportResult{}, fmt.Errorf("%w: use INSERT statements in the console instead", ErrNoTransactions)
	}
	if d.denyWrites {
		return ImportResult{}, ErrReadOnly
	}
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return ImportResult{}, err
	}
	if !info.Editable() {
		return ImportResult{}, ErrNoPrimaryKey
	}
	delimiter := options.Delimiter
	if delimiter == 0 {
		delimiter = ','
	}
	reader := csv.NewReader(skipBOM(bufio.NewReader(input)))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true

	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return ImportResult{}, fmt.Errorf("%w: the file is empty", ErrBadValue)
	}
	if err != nil {
		return ImportResult{}, fmt.Errorf("%w: header: %w", ErrBadValue, err)
	}
	columns, err := matchColumns(info, header)
	if err != nil {
		return ImportResult{}, err
	}
	names := make([]string, len(columns))
	marks := make([]string, len(columns))
	for index, column := range columns {
		names[index] = d.dialect.QuoteIdent(column.Name)
		marks[index] = d.dialect.Placeholder(index + 1)
	}
	statement := "INSERT INTO " + d.dialect.QuoteTable(schema, table) + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, fmt.Errorf("begin import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	prepared, err := tx.PrepareContext(ctx, statement)
	if err != nil {
		return ImportResult{}, fmt.Errorf("%w: %w", ErrBadValue, err)
	}
	defer func() { _ = prepared.Close() }()

	count := 0
	args := make([]any, len(columns))
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ImportResult{}, fmt.Errorf("%w: %w", ErrBadValue, err) // csv errors name their line
		}
		line, _ := reader.FieldPos(0)
		if len(record) == 1 && record[0] == "" && len(header) > 1 {
			continue // a blank line
		}
		if len(record) != len(header) {
			return ImportResult{}, fmt.Errorf("%w: line %d has %d fields, the header has %d", ErrBadValue, line, len(record), len(header))
		}
		if count >= MaxImportRows {
			return ImportResult{}, fmt.Errorf("%w: at most %d rows per import", ErrBadValue, MaxImportRows)
		}
		for index, field := range record {
			args[index] = field
			if field == "" && options.EmptyAsNull {
				args[index] = nil
			}
			if convert, ok := d.dialect.(interface{ keyArg(Column, string) any }); ok && args[index] != nil {
				args[index] = convert.keyArg(columns[index], field)
			}
		}
		if _, err := prepared.ExecContext(ctx, args...); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return ImportResult{}, err
			}
			return ImportResult{}, fmt.Errorf("%w: line %d: %w", ErrBadValue, line, err)
		}
		count++
	}
	if options.DryRun {
		return ImportResult{Rows: count, DryRun: true}, nil
	}
	if err := commit(tx); err != nil {
		return ImportResult{}, err
	}
	return ImportResult{Rows: count}, nil
}

func commit(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit: %w", ErrBadValue, err)
	}
	return nil
}

// matchColumns maps header names to table columns, exact names first, then
// ignoring case. Unknown and repeated names are refused.
func matchColumns(info TableInfo, header []string) ([]Column, error) {
	columns := make([]Column, 0, len(header))
	used := map[string]bool{}
	var unknown []string
	for _, raw := range header {
		name := strings.TrimSpace(raw)
		column, ok := info.column(name)
		if !ok {
			for _, candidate := range info.Columns {
				if strings.EqualFold(candidate.Name, name) {
					column, ok = candidate, true
					break
				}
			}
		}
		switch {
		case !ok:
			unknown = append(unknown, name)
		case used[column.Name]:
			return nil, fmt.Errorf("%w: column %q appears twice in the header", ErrBadValue, column.Name)
		default:
			used[column.Name] = true
			columns = append(columns, column)
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("%w: the file has columns the table lacks: %s", ErrBadValue, strings.Join(unknown, ", "))
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("%w: the header names no column", ErrBadValue)
	}
	return columns, nil
}

// skipBOM drops a leading UTF-8 byte order mark, which spreadsheet exports add.
func skipBOM(reader *bufio.Reader) io.Reader {
	if head, err := reader.Peek(3); err == nil && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
		_, _ = reader.Discard(3)
	}
	return reader
}
