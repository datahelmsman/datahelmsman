package sqldb

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// MaxPageSize bounds how many rows one request may ask for.
const MaxPageSize = 500

// maxCellRunes truncates long values in grids; the full value is available in
// the record editor.
const maxCellRunes = 200

// SortKey orders by one column.
type SortKey struct {
	Column string
	Desc   bool
}

// ReadRequest selects rows of one table.
type ReadRequest struct {
	// Where and OrderBy are raw SQL fragments typed by the user; they are
	// checked by sqlcheck.Fragment and run in a read-only context.
	Where, OrderBy string
	// Sort is the order chosen by clicking column headers; it applies when
	// OrderBy is empty.
	Sort          []SortKey
	Limit, Offset int
}

// Cell is one value ready for display.
type Cell struct {
	Text string
	Null bool
	// Binary marks values that are not text; Text then describes them.
	Binary bool
	// Truncated marks values cut for display.
	Truncated bool
}

// Result is one page of rows.
type Result struct {
	Columns []Column
	Rows    [][]Cell
	// Total counts rows matching the filter.
	Total int64
	// Keys holds, per row, the full primary key values in key order; a nil
	// entry marks a row that cannot be addressed (binary key). The slice is
	// nil for tables and views without a primary key, which are read-only.
	Keys [][]string
}

// Read returns one page of a table or view.
func (d *DB) Read(ctx context.Context, schema, table string, request ReadRequest) (Result, error) {
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return Result{}, err
	}
	where, order, err := d.clauses(info, request)
	if err != nil {
		return Result{Columns: info.Columns}, err
	}
	limit := min(max(request.Limit, 1), MaxPageSize)
	offset := max(request.Offset, 0)
	from := d.dialect.QuoteTable(schema, table)

	var result Result
	result.Columns = info.Columns
	err = d.readOnly(ctx, func(q Querier) error {
		if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+from+where).Scan(&result.Total); err != nil {
			return filterError(err)
		}
		paged := "SELECT " + d.selectList(info) + " FROM " + from + where + order + d.dialect.Page(limit, offset, order != "")
		rows, err := q.QueryContext(ctx, paged)
		if err != nil {
			return filterError(err)
		}
		defer func() { _ = rows.Close() }()
		result.Rows, result.Keys, err = scanRows(rows, info)
		return err
	})
	return result, err
}

// clauses validates the user's filter fragments and returns the WHERE and
// ORDER BY clauses (with their keywords, or empty).
func (d *DB) clauses(info TableInfo, request ReadRequest) (where, order string, err error) {
	opts := d.dialect.CheckOptions()
	if err := sqlcheck.Fragment(request.Where, opts, false); err != nil {
		return "", "", fmt.Errorf("%w: where: %w", ErrBadFilter, err)
	}
	if err := sqlcheck.Fragment(request.OrderBy, opts, true); err != nil {
		return "", "", fmt.Errorf("%w: order by: %w", ErrBadFilter, err)
	}
	if strings.TrimSpace(request.Where) != "" {
		where = " WHERE (" + request.Where + ")"
	}
	order = strings.TrimSpace(request.OrderBy)
	if order == "" {
		order = d.sortClause(info, request.Sort)
	}
	if order != "" {
		order = " ORDER BY " + order
	}
	return where, order, nil
}

// filterError marks server errors from user supplied fragments as filter
// problems; other errors pass through.
func filterError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrBadFilter, err)
}

func (d *DB) sortClause(info TableInfo, sort []SortKey) string {
	var parts []string
	for _, key := range sort {
		for _, column := range info.Columns {
			if column.Name != key.Column {
				continue
			}
			part := d.dialect.QuoteIdent(column.Name)
			if key.Desc {
				part += " DESC"
			}
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, ", ")
}

func scanRows(rows *sql.Rows, info TableInfo) ([][]Cell, [][]string, error) {
	width := len(info.Columns)
	key := info.PrimaryKey()
	if info.Table.View {
		key = nil
	}
	var out [][]Cell
	var keys [][]string
	for rows.Next() {
		values := make([]any, width)
		pointers := make([]any, width)
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, nil, fmt.Errorf("scan row: %w", err)
		}
		cells := make([]Cell, width)
		for index, value := range values {
			cells[index] = FormatCell(value)
		}
		out = append(out, cells)
		if len(key) > 0 {
			keys = append(keys, keyOf(info, key, values))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, filterError(err)
	}
	return out, keys, nil
}

// keyOf renders the primary key of one row in full; nil if a part is not
// text, because such a key cannot travel in a URL and compare reliably.
func keyOf(info TableInfo, key []Column, values []any) []string {
	out := make([]string, 0, len(key))
	for _, part := range key {
		for index, column := range info.Columns {
			if column.Name != part.Name {
				continue
			}
			cell := formatCell(values[index], -1)
			if cell.Null || cell.Binary {
				return nil
			}
			out = append(out, cell.Text)
		}
	}
	return out
}

// FormatCell renders a driver value for display.
func FormatCell(value any) Cell { return formatCell(value, maxCellRunes) }

// formatCell renders value; limit < 0 keeps long text whole.
func formatCell(value any, limit int) Cell {
	truncate := func(text string) Cell { return truncateText(text, limit) }
	switch v := value.(type) {
	case nil:
		return Cell{Null: true, Text: "NULL"}
	case []byte:
		if utf8.Valid(v) && !strings.ContainsRune(string(v), 0) {
			return truncate(string(v))
		}
		preview := hex.EncodeToString(v[:min(len(v), 8)])
		return Cell{Binary: true, Text: fmt.Sprintf("<%d bytes> 0x%s", len(v), preview)}
	case time.Time:
		return Cell{Text: v.Format(time.RFC3339Nano)}
	case string:
		return truncate(v)
	case bool:
		return Cell{Text: fmt.Sprint(v)}
	default:
		return truncate(fmt.Sprint(v))
	}
}

func truncateText(text string, limit int) Cell {
	if limit < 0 || utf8.RuneCountInString(text) <= limit {
		return Cell{Text: text}
	}
	runes := []rune(text)
	return Cell{Text: string(runes[:limit]) + "…", Truncated: true}
}
