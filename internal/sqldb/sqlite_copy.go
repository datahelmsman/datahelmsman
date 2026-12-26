package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
)

// same compares the files, whatever names lead to them.
func (sqliteDialect) same(ctx context.Context, source, target Querier) (bool, error) {
	var infos [2]os.FileInfo
	for index, q := range []Querier{source, target} {
		var file string
		if err := q.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
			return false, err
		}
		info, err := os.Stat(file)
		if err != nil {
			return false, err
		}
		infos[index] = info
	}
	return os.SameFile(infos[0], infos[1]), nil
}

func (sqliteDialect) target(ctx context.Context, conn *sql.Conn) (*sql.Tx, error) {
	// Tables are replaced one by one; verify checks the keys at the end. The
	// setting has no effect inside a transaction.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return nil, fmt.Errorf("begin copy: %w", err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin copy: %w", err)
	}
	return tx, nil
}

// blockers finds triggers only the target has; those of the source are copied.
func (sqliteDialect) blockers(ctx context.Context, source, target Querier, _ copySet, _ string, replaced []Table) ([]string, error) {
	const query = `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = ? ORDER BY name`
	var blockers []string
	for _, table := range replaced {
		old, err := textColumn(ctx, target, query, table.Name)
		if err != nil {
			return nil, fmt.Errorf("triggers of %s: %w", table.Name, err)
		}
		brought, err := textColumn(ctx, source, query, table.Name)
		if err != nil {
			return nil, fmt.Errorf("triggers of %s: %w", table.Name, err)
		}
		old = slices.DeleteFunc(old, func(name string) bool { return slices.Contains(brought, name) })
		if len(old) > 0 {
			blockers = append(blockers, fmt.Sprintf("%s has triggers in the target that would be lost: %s", table.Name, strings.Join(old, ", ")))
		}
	}
	return blockers, nil
}

func (d sqliteDialect) drops(_ context.Context, _ Querier, replaced []Table) ([]string, error) {
	var views, tables []string
	for _, table := range replaced {
		if table.View {
			views = append(views, "DROP VIEW "+d.QuoteIdent(table.Name))
		} else {
			tables = append(tables, "DROP TABLE "+d.QuoteIdent(table.Name))
		}
	}
	return append(views, tables...), nil
}

func (d sqliteDialect) structure(ctx context.Context, q Querier, set copySet) ([]string, error) {
	statements, err := d.pre(ctx, q, nil, set.tables)
	if err != nil {
		return nil, err
	}
	for _, statement := range statements {
		if strings.HasPrefix(strings.ToUpper(statement), "CREATE VIRTUAL") {
			return nil, fmt.Errorf("%w: virtual tables (full-text search and the like) are not copied", ErrUnsupported)
		}
	}
	return statements, nil
}

func (d sqliteDialect) finish(ctx context.Context, q Querier, set copySet) ([]string, error) {
	statements, err := d.post(ctx, q, nil, set.tables)
	if err != nil {
		return nil, err
	}
	// In creation order, as a view can only name what exists.
	order, err := textColumn(ctx, q, `SELECT name FROM sqlite_master WHERE type = 'view' ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("views: %w", err)
	}
	views := slices.Clone(set.views)
	slices.SortFunc(views, func(a, b Table) int { return slices.Index(order, a.Name) - slices.Index(order, b.Name) })
	created, err := d.views(ctx, q, views)
	if err != nil {
		return nil, err
	}
	return append(statements, created...), nil
}

// verify fails on broken references from or to a copied table.
func (sqliteDialect) verify(ctx context.Context, tx *sql.Tx, set copySet) error {
	rows, err := tx.QueryContext(ctx, `SELECT "table", "parent" FROM pragma_foreign_key_check`)
	if err != nil {
		return fmt.Errorf("check foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	copied := func(name string) bool {
		return slices.ContainsFunc(set.tables, func(t TableInfo) bool { return strings.EqualFold(t.Table.Name, name) })
	}
	for rows.Next() {
		var table, parent string
		if err := rows.Scan(&table, &parent); err != nil {
			return fmt.Errorf("check foreign keys: %w", err)
		}
		if copied(table) || copied(parent) {
			return fmt.Errorf("%w: rows of %s would point to rows missing in %s", ErrCopyBlocked, table, parent)
		}
	}
	return rows.Err()
}
