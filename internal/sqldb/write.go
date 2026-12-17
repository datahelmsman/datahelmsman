package sqldb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrReadOnly reports a write to a read-only connection.
	ErrReadOnly = errors.New("connection is read-only")
	// ErrNoPrimaryKey reports a table or view whose rows cannot be addressed.
	ErrNoPrimaryKey = errors.New("table has no primary key, its rows are read-only")
	// ErrConflict reports that a row changed since it was loaded.
	ErrConflict = errors.New("the row was changed by someone else")
	// ErrBadValue reports input the server refused; the message is for the user.
	ErrBadValue = errors.New("invalid value")
	// ErrNoTransactions reports an operation that promises all-or-nothing on
	// an engine connection that cannot roll back.
	ErrNoTransactions = fmt.Errorf("%w: this connection cannot roll back, so an operation that must be all-or-nothing is refused", ErrBadValue)
)

// FieldValue is one submitted column value. Text is passed to the server as
// a parameter and converted there, so the server's own rules for numbers,
// booleans, dates and JSON apply.
type FieldValue struct {
	Text string
	// Null stores SQL NULL.
	Null bool
	// Default (insert only) leaves the column out so its default applies.
	Default bool
}

// Row is one loaded record for editing.
type Row struct {
	Info TableInfo
	// Cells holds the complete values, in column order.
	Cells []Cell
	// Revision identifies this version of the row for conflict detection.
	Revision string
}

// Editable reports whether rows of the table can be inserted, changed and
// deleted: tables with a primary key, not views.
func (t TableInfo) Editable() bool { return !t.Table.View && len(t.PrimaryKey()) > 0 }

// Columns returns the table and its columns.
func (d *DB) Columns(ctx context.Context, schema, table string) (TableInfo, error) {
	return d.info(ctx, schema, table, false)
}

// revisionOf hashes a row so a later write can tell whether it changed.
func revisionOf(values []any) string {
	hash := sha256.New()
	for _, value := range values {
		switch v := value.(type) {
		case nil:
			hash.Write([]byte("\x00N"))
		case []byte:
			_, _ = fmt.Fprintf(hash, "\x00b%d:", len(v))
			hash.Write(v)
		case time.Time:
			_, _ = fmt.Fprintf(hash, "\x00t%s", v.UTC().Format(time.RFC3339Nano))
		default:
			_, _ = fmt.Fprintf(hash, "\x00%T:%v", v, v)
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// selectList is the column list of row reads. Engines whose driver cannot
// hand some column types over as text convert them in the query.
func (d *DB) selectList(info TableInfo) string {
	if custom, ok := d.dialect.(interface{ selectList(TableInfo) string }); ok {
		return custom.selectList(info)
	}
	return "*"
}

// lockedSelect reads the row for condition and locks it until the end of the
// transaction.
func (d *DB) lockedSelect(info TableInfo, condition string) string {
	table := d.dialect.QuoteTable(info.Table.Schema, info.Table.Name)
	if custom, ok := d.dialect.(interface {
		lockedSelect(string, string, string) string
	}); ok {
		return custom.lockedSelect(d.selectList(info), table, condition)
	}
	return "SELECT " + d.selectList(info) + " FROM " + table + " WHERE " + condition + d.dialect.LockSuffix()
}

// keyCondition builds "pk1 = $n AND pk2 = $n+1" for the given key, which must
// contain exactly the primary key columns. start is the first placeholder.
func (d *DB) keyCondition(info TableInfo, key map[string]string, start int) (string, []any, error) {
	if !info.Editable() {
		return "", nil, ErrNoPrimaryKey
	}
	pk := info.PrimaryKey()
	if len(key) != len(pk) {
		return "", nil, fmt.Errorf("%w: key must name exactly the primary key columns", ErrNotFound)
	}
	parts := make([]string, 0, len(pk))
	args := make([]any, 0, len(pk))
	for index, column := range pk {
		value, ok := key[column.Name]
		if !ok {
			return "", nil, fmt.Errorf("%w: key lacks column %q", ErrNotFound, column.Name)
		}
		parts = append(parts, d.dialect.QuoteIdent(column.Name)+" = "+d.dialect.Placeholder(start+index))
		if convert, ok := d.dialect.(interface{ keyArg(Column, string) any }); ok {
			args = append(args, convert.keyArg(column, value))
		} else {
			args = append(args, value)
		}
	}
	return strings.Join(parts, " AND "), args, nil
}

// Row loads one record by primary key.
func (d *DB) Row(ctx context.Context, schema, table string, key map[string]string) (Row, error) {
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return Row{}, err
	}
	condition, args, err := d.keyCondition(info, key, 1)
	if err != nil {
		return Row{}, err
	}
	rows, err := d.sql.QueryContext(ctx, "SELECT "+d.selectList(info)+" FROM "+d.dialect.QuoteTable(schema, table)+" WHERE "+condition, args...)
	if err != nil {
		return Row{}, fmt.Errorf("load row: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Row{}, err
		}
		return Row{}, fmt.Errorf("%w: row", ErrNotFound)
	}
	values := make([]any, len(info.Columns))
	pointers := make([]any, len(values))
	for index := range values {
		pointers[index] = &values[index]
	}
	if err := rows.Scan(pointers...); err != nil {
		return Row{}, fmt.Errorf("scan row: %w", err)
	}
	row := Row{Info: info, Revision: revisionOf(values), Cells: make([]Cell, len(values))}
	for index, value := range values {
		row.Cells[index] = formatCell(value, -1)
	}
	return row, nil
}

// writableColumns maps submitted values to catalog columns in table order,
// refusing names that are not columns.
func writableColumns(info TableInfo, values map[string]FieldValue) ([]Column, error) {
	known := make(map[string]bool, len(info.Columns))
	var columns []Column
	for _, column := range info.Columns {
		known[column.Name] = true
		if _, ok := values[column.Name]; ok {
			columns = append(columns, column)
		}
	}
	for name := range values {
		if !known[name] {
			return nil, fmt.Errorf("%w: unknown column %q", ErrBadValue, name)
		}
	}
	return columns, nil
}

func fieldArg(value FieldValue) any {
	if value.Null {
		return nil
	}
	return value.Text
}

// exec runs a write and turns server errors about the data into ErrBadValue.
func (d *DB) exec(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, statement string, args ...any,
) (int64, error) {
	result, err := q.ExecContext(ctx, statement, args...)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, err
		}
		return 0, fmt.Errorf("%w: %w", ErrBadValue, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}
	return affected, nil
}

// Insert adds a row. Columns not mentioned, or marked Default, take their
// default value.
func (d *DB) Insert(ctx context.Context, schema, table string, values map[string]FieldValue) error {
	if d.denyWrites {
		return ErrReadOnly
	}
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return err
	}
	if !info.Editable() {
		return ErrNoPrimaryKey
	}
	columns, err := writableColumns(info, values)
	if err != nil {
		return err
	}
	var names, marks []string
	var args []any
	for _, column := range columns {
		value := values[column.Name]
		if value.Default {
			continue
		}
		names = append(names, d.dialect.QuoteIdent(column.Name))
		args = append(args, fieldArg(value))
		marks = append(marks, d.dialect.Placeholder(len(args)))
	}
	statement := "INSERT INTO " + d.dialect.QuoteTable(schema, table) + " DEFAULT VALUES"
	if empty, ok := d.dialect.(interface{ emptyInsert(string) string }); ok {
		statement = empty.emptyInsert(d.dialect.QuoteTable(schema, table))
	}
	if len(names) > 0 {
		statement = "INSERT INTO " + d.dialect.QuoteTable(schema, table) + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
	}
	_, err = d.exec(ctx, d.sql, statement, args...)
	return err
}

// Update changes the row identified by key, provided it still has the given
// revision. Primary key columns cannot be changed.
func (d *DB) Update(ctx context.Context, schema, table string, key map[string]string, revision string, values map[string]FieldValue) error {
	if d.denyWrites {
		return ErrReadOnly
	}
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return err
	}
	columns, err := writableColumns(info, values)
	if err != nil {
		return err
	}
	var sets []string
	var args []any
	for _, column := range columns {
		if column.PK > 0 {
			return fmt.Errorf("%w: primary key column %q cannot be changed", ErrBadValue, column.Name)
		}
		args = append(args, fieldArg(values[column.Name]))
		sets = append(sets, d.dialect.QuoteIdent(column.Name)+" = "+d.dialect.Placeholder(len(args)))
	}
	if len(sets) == 0 {
		return nil
	}
	condition, keyArgs, err := d.keyCondition(info, key, len(args)+1)
	if err != nil {
		return err
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := d.checkRevision(ctx, tx, info, key, revision); err != nil {
		return err
	}
	affected, err := d.exec(ctx, tx, "UPDATE "+d.dialect.QuoteTable(schema, table)+" SET "+strings.Join(sets, ", ")+" WHERE "+condition, append(args, keyArgs...)...)
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%w: row", ErrNotFound)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrBadValue, err)
	}
	return nil
}

// lockRow reads the row with the given key, locking it where the engine can.
func (d *DB) lockRow(ctx context.Context, tx *sql.Tx, info TableInfo, key map[string]string) ([]any, error) {
	condition, args, err := d.keyCondition(info, key, 1)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, d.lockedSelect(info, condition), args...)
	if err != nil {
		return nil, fmt.Errorf("lock row: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: row", ErrNotFound)
	}
	values := make([]any, len(info.Columns))
	pointers := make([]any, len(values))
	for index := range values {
		pointers[index] = &values[index]
	}
	if err := rows.Scan(pointers...); err != nil {
		return nil, fmt.Errorf("scan row: %w", err)
	}
	return values, nil
}

// checkRevision locks the row and compares its current revision. An empty
// revision skips the check.
func (d *DB) checkRevision(ctx context.Context, tx *sql.Tx, info TableInfo, key map[string]string, revision string) error {
	values, err := d.lockRow(ctx, tx, info, key)
	if err != nil {
		return err
	}
	if revision != "" && revisionOf(values) != revision {
		return ErrConflict
	}
	return nil
}

// Delete removes the row identified by key.
func (d *DB) Delete(ctx context.Context, schema, table string, key map[string]string) error {
	if d.denyWrites {
		return ErrReadOnly
	}
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return err
	}
	condition, args, err := d.keyCondition(info, key, 1)
	if err != nil {
		return err
	}
	affected, err := d.exec(ctx, d.sql, "DELETE FROM "+d.dialect.QuoteTable(schema, table)+" WHERE "+condition, args...)
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%w: row", ErrNotFound)
	}
	return nil
}
