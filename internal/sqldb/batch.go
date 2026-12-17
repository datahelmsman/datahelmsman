package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// MaxBatchChanges bounds how many rows one batch may touch.
const MaxBatchChanges = 500

// RowChange is one pending change of a batch: an update or a delete of the
// row with the given primary key.
type RowChange struct {
	Key    map[string]string
	Delete bool
	// Values are the new values of the changed columns; Original holds what
	// the user saw for those columns. The batch fails with ErrConflict when
	// the stored value no longer matches.
	Values, Original map[string]FieldValue
}

// ApplyChanges runs all changes in one transaction: either every row is
// changed or none is. Errors name the 1-based position of the failing change.
func (d *DB) ApplyChanges(ctx context.Context, schema, table string, changes []RowChange) error {
	if d.denyWrites {
		return ErrReadOnly
	}
	if len(changes) == 0 {
		return nil
	}
	if len(changes) > 1 && !d.transactional() {
		return fmt.Errorf("%w: apply the changes one at a time", ErrNoTransactions)
	}
	if len(changes) > MaxBatchChanges {
		return fmt.Errorf("%w: at most %d changes at once", ErrBadValue, MaxBatchChanges)
	}
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return err
	}
	if !info.Editable() {
		return ErrNoPrimaryKey
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for index, change := range changes {
		if err := d.applyChange(ctx, tx, info, change); err != nil {
			return fmt.Errorf("change %d: %w", index+1, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrBadValue, err)
	}
	return nil
}

func (d *DB) applyChange(ctx context.Context, tx *sql.Tx, info TableInfo, change RowChange) error {
	table := d.dialect.QuoteTable(info.Table.Schema, info.Table.Name)
	if change.Delete {
		condition, args, err := d.keyCondition(info, change.Key, 1)
		if err != nil {
			return err
		}
		return d.expectOne(ctx, tx, "DELETE FROM "+table+" WHERE "+condition, args)
	}
	columns, err := writableColumns(info, change.Values)
	if err != nil {
		return err
	}
	var sets []string
	var args []any
	for _, column := range columns {
		if column.PK > 0 {
			return fmt.Errorf("%w: primary key column %q cannot be changed", ErrBadValue, column.Name)
		}
		args = append(args, fieldArg(change.Values[column.Name]))
		sets = append(sets, d.dialect.QuoteIdent(column.Name)+" = "+d.dialect.Placeholder(len(args)))
	}
	if len(sets) == 0 {
		return nil
	}
	if err := d.checkOriginal(ctx, tx, info, change); err != nil {
		return err
	}
	condition, keyArgs, err := d.keyCondition(info, change.Key, len(args)+1)
	if err != nil {
		return err
	}
	return d.expectOne(ctx, tx, "UPDATE "+table+" SET "+strings.Join(sets, ", ")+" WHERE "+condition, append(args, keyArgs...))
}

// checkOriginal locks the row and compares the changed columns with what the
// user saw when the batch was prepared.
func (d *DB) checkOriginal(ctx context.Context, tx *sql.Tx, info TableInfo, change RowChange) error {
	values, err := d.lockRow(ctx, tx, info, change.Key)
	if err != nil {
		return err
	}
	for index, column := range info.Columns {
		_, changed := change.Values[column.Name]
		if !changed {
			continue
		}
		original, known := change.Original[column.Name]
		if !known {
			continue
		}
		cell := formatCell(values[index], -1)
		same := (original.Null && cell.Null) ||
			(!original.Null && !cell.Null && normalizeNewlines(original.Text) == normalizeNewlines(cell.Text))
		if !same {
			return ErrConflict
		}
	}
	return nil
}

func normalizeNewlines(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

func (d *DB) expectOne(ctx context.Context, tx *sql.Tx, statement string, args []any) error {
	affected, err := d.exec(ctx, tx, statement, args...)
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%w: row", ErrNotFound)
	}
	return nil
}
