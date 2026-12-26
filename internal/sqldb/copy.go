package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var (
	// ErrCopyExists reports a target that would be replaced without consent.
	ErrCopyExists = errors.New("the target already has these")
	// ErrCopyBlocked reports something that keeps a copy from being safe.
	ErrCopyBlocked = errors.New("cannot copy")
)

// CopyScope selects one table or view, or with an empty Table a whole schema.
// It keeps its schema name in the target.
type CopyScope struct{ Schema, Table string }

// CopyOptions tune Copy.
type CopyOptions struct {
	// Replace allows replacing tables and views of the target.
	Replace bool
	// DryRun only rehearses: the structure is built in the target inside a
	// transaction that is rolled back, so the server itself reports what
	// would fail.
	DryRun bool
	// Progress, when not nil, is told the tables done of all, the current one
	// and the rows written to it.
	Progress func(done, tables int, table string, rows int64)
}

// ReplacedTable is a table or view of the target that the copy replaces.
type ReplacedTable struct {
	Name string
	View bool
	// Rows it holds now; only counted by a dry run, and not for views.
	Rows int64
}

// CopyPlan says what a copy does.
type CopyPlan struct {
	Create  []string
	Replace []ReplacedTable
	// Notes name what is not copied or gets lost; Blockers why it cannot run.
	Notes, Blockers []string
}

// copySet is what one copy covers.
type copySet struct {
	schema string
	whole  bool
	tables []TableInfo
	views  []Table
}

func (s copySet) names() []Table {
	all := make([]Table, 0, len(s.tables)+len(s.views))
	for _, info := range s.tables {
		all = append(all, info.Table)
	}
	return append(all, s.views...)
}

// copier is what an engine contributes to a copy, on top of the dump.
type copier interface {
	dumper
	// same reports whether both sides are one database.
	same(ctx context.Context, source, target Querier) (bool, error)
	// target prepares the session before, and the transaction after, begin.
	target(ctx context.Context, conn *sql.Conn) (*sql.Tx, error)
	// blockers inspects the objects of the target that would be replaced.
	blockers(ctx context.Context, source, target Querier, replaced []Table) ([]string, error)
	drops(ctx context.Context, target Querier, replaced []Table) ([]string, error)
	// structure is what runs before the rows, finish what runs after them.
	structure(ctx context.Context, q Querier, set copySet) ([]string, error)
	finish(ctx context.Context, q Querier, set copySet) ([]string, error)
	// verify checks the result before it is committed.
	verify(ctx context.Context, tx *sql.Tx, set copySet) error
}

// Copy copies a table or a schema from source to target, both of the same
// engine. It is one transaction on the target: after an error or a cancelled
// context the target is as it was.
func Copy(ctx context.Context, source, target *DB, scope CopyScope, options CopyOptions) (CopyPlan, error) {
	var plan CopyPlan
	engine, ok := source.dialect.(copier)
	if !ok || source.dialect.Kind() != target.dialect.Kind() || source.noReadTx || target.noReadTx {
		return plan, fmt.Errorf("%w: copying is not available for this kind of database", ErrUnsupported)
	}
	if target.denyWrites {
		return plan, ErrReadOnly
	}

	handle := source.sql
	if source.read != nil {
		handle = source.read
	}
	read := source.readOnlyTx(dumpIsolation(source.dialect))
	if source.dialect.Kind() == "sqlite" {
		read.ReadOnly = false
	}
	from, err := handle.BeginTx(ctx, read)
	if err != nil {
		return plan, fmt.Errorf("begin reading the source: %w", err)
	}
	defer func() { _ = from.Rollback() }()
	if _, err := engine.begin(ctx, from); err != nil {
		return plan, err
	}
	same, err := engine.same(ctx, from, target.sql)
	if err != nil {
		return plan, fmt.Errorf("compare the databases: %w", err)
	}
	if same {
		return plan, fmt.Errorf("%w: source and target are the same database", ErrCopyBlocked)
	}
	set, notes, err := source.copySet(ctx, from, engine, scope)
	if err != nil {
		return plan, err
	}
	if engine, ok := engine.(interface{ notes(copySet) []string }); ok {
		notes = append(notes, engine.notes(set)...)
	}
	plan.Notes = notes

	conn, err := target.sql.Conn(ctx)
	if err != nil {
		return plan, err
	}
	defer func() {
		// The session settings of the copy must not reach anyone else.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	to, err := engine.target(ctx, conn)
	if err != nil {
		return plan, err
	}
	defer func() { _ = to.Rollback() }()

	// A schema the target lacks holds nothing yet.
	var existing []Table
	schemas, err := target.dialect.Schemas(ctx, to)
	if err != nil {
		return plan, err
	}
	if contains(schemas, scope.Schema) {
		if existing, err = target.dialect.Tables(ctx, to, scope.Schema); err != nil {
			return plan, err
		}
	}
	var replaced []Table
	for _, item := range set.names() {
		index := slices.IndexFunc(existing, func(t Table) bool { return t.Name == item.Name })
		if index < 0 {
			plan.Create = append(plan.Create, item.Name)
			continue
		}
		old := existing[index]
		replaced = append(replaced, old)
		entry := ReplacedTable{Name: old.Name, View: old.View}
		if options.DryRun && !old.View {
			query := "SELECT COUNT(*) FROM " + target.dialect.QuoteTable(old.Schema, old.Name)
			if err := to.QueryRowContext(ctx, query).Scan(&entry.Rows); err != nil {
				return plan, fmt.Errorf("count %s: %w", old.Name, err)
			}
		}
		plan.Replace = append(plan.Replace, entry)
	}
	if plan.Blockers, err = engine.blockers(ctx, from, to, replaced); err != nil {
		return plan, err
	}
	if len(plan.Blockers) > 0 {
		if options.DryRun {
			return plan, nil
		}
		return plan, fmt.Errorf("%w: %s", ErrCopyBlocked, strings.Join(plan.Blockers, "; "))
	}
	if len(replaced) > 0 && !options.Replace && !options.DryRun {
		names := make([]string, len(replaced))
		for index, table := range replaced {
			names[index] = table.Name
		}
		return plan, fmt.Errorf("%w: %s", ErrCopyExists, strings.Join(names, ", "))
	}

	err = source.runCopy(ctx, from, to, engine, set, replaced, options)
	if options.DryRun {
		if err != nil {
			plan.Blockers = append(plan.Blockers, err.Error())
		}
		return plan, ctx.Err()
	}
	if err != nil {
		return plan, err
	}
	return plan, commit(to)
}

// copySet lists what the scope covers.
func (d *DB) copySet(ctx context.Context, q Querier, engine copier, scope CopyScope) (copySet, []string, error) {
	set := copySet{schema: scope.Schema, whole: scope.Table == ""}
	var notes []string
	schemas, err := d.dialect.Schemas(ctx, q)
	if err != nil {
		return set, nil, err
	}
	if !contains(schemas, scope.Schema) {
		return set, nil, fmt.Errorf("%w: schema %q", ErrNotFound, scope.Schema)
	}
	tables, err := d.dialect.Tables(ctx, q, scope.Schema)
	if err != nil {
		return set, nil, err
	}
	for _, table := range tables {
		if scope.Table != "" && table.Name != scope.Table {
			continue
		}
		if reason := engine.skip(table); reason != "" {
			notes = append(notes, fmt.Sprintf("%s is left out: %s", table.Name, reason))
			continue
		}
		if table.View {
			set.views = append(set.views, table)
			continue
		}
		columns, err := d.dialect.Columns(ctx, q, table)
		if err != nil {
			return set, nil, err
		}
		set.tables = append(set.tables, TableInfo{Table: table, Columns: columns})
	}
	if len(set.tables)+len(set.views) == 0 {
		return set, nil, fmt.Errorf("%w: nothing to copy", ErrNotFound)
	}
	return set, notes, nil
}

func (d *DB) runCopy(ctx context.Context, from, to *sql.Tx, engine copier, set copySet, replaced []Table, options CopyOptions) error {
	run := func(statements []string) error {
		for _, statement := range statements {
			if _, err := to.ExecContext(ctx, statement); err != nil {
				first, _, _ := strings.Cut(statement, "\n")
				return fmt.Errorf("%s: %w", strings.TrimSuffix(first, " ("), err)
			}
		}
		return nil
	}
	structure, err := engine.structure(ctx, from, set)
	if err != nil {
		return err
	}
	drops, err := engine.drops(ctx, to, replaced)
	if err != nil {
		return err
	}
	if err := run(append(drops, structure...)); err != nil {
		return err
	}
	if !options.DryRun {
		framed, _ := engine.(interface {
			before(TableInfo) []string
			after(TableInfo) []string
		})
		for done, info := range set.tables {
			var written int64
			report := func() {
				if options.Progress != nil {
					options.Progress(done, len(set.tables), info.Table.Name, written)
				}
			}
			report()
			if framed != nil {
				if err := run(framed.before(info)); err != nil {
					return err
				}
			}
			err := d.dumpRows(ctx, from, engine, info, func(statement string, rows int) error {
				if _, err := to.ExecContext(ctx, statement); err != nil {
					return fmt.Errorf("write %s: %w", info.Table.Name, err)
				}
				written += int64(rows)
				report()
				return nil
			})
			if err != nil {
				return err
			}
			if framed != nil {
				if err := run(framed.after(info)); err != nil {
					return err
				}
			}
		}
	}
	finish, err := engine.finish(ctx, from, set)
	if err != nil {
		return err
	}
	if err := run(finish); err != nil {
		return err
	}
	if options.DryRun {
		return nil
	}
	if options.Progress != nil {
		options.Progress(len(set.tables), len(set.tables), "", 0)
	}
	return engine.verify(ctx, to, set)
}

// textColumn reads a result of one text column.
func textColumn(ctx context.Context, q Querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		list = append(list, name)
	}
	return list, rows.Err()
}
