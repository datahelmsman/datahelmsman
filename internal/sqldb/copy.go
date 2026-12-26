package sqldb

import (
	"context"
	"database/sql"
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
type CopyScope struct {
	Schema, Table string
	// Target is the database of the same content in the target, where that may
	// differ (MySQL, MariaDB); empty keeps the name of Schema.
	Target string
}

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

// copier is what an engine contributes to a copy, on top of the dump. It also
// is a txCopier or a swapper.
type copier interface {
	dumper
	// same reports whether both sides are one database.
	same(ctx context.Context, source, target Querier) (bool, error)
	// target prepares the session before, and the transaction after, begin.
	target(ctx context.Context, conn *sql.Conn) (*sql.Tx, error)
	// blockers inspects what stands in the way in the database into.
	blockers(ctx context.Context, source, target Querier, set copySet, into string, replaced []Table) ([]string, error)
}

// txCopier copies inside one transaction, where DDL can be rolled back.
type txCopier interface {
	copier
	drops(ctx context.Context, target Querier, replaced []Table) ([]string, error)
	// structure is what runs before the rows, finish what runs after them.
	structure(ctx context.Context, q Querier, set copySet) ([]string, error)
	finish(ctx context.Context, q Querier, set copySet) ([]string, error)
	// verify checks the result before it is committed.
	verify(ctx context.Context, tx *sql.Tx, set copySet) error
}

// swapper copies where DDL cannot be rolled back: it builds beside the target
// and exchanges at the end.
type swapper interface {
	copier
	swap(ctx context.Context, job copyJob) error
}

// copyJob is what a swapper works with.
type copyJob struct {
	from     *sql.Tx
	target   *DB
	conn     *sql.Conn
	set      copySet
	into     string
	replaced []Table
	dryRun   bool
	// rows copies the rows of a table through run into the table of the same
	// name in the schema given.
	rows func(done int, info TableInfo, schema string) error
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
	from, done, err := ownTx(ctx, handle, read)
	if err != nil {
		return plan, fmt.Errorf("begin reading the source: %w", err)
	}
	defer done()
	if _, err := engine.begin(ctx, from); err != nil {
		return plan, err
	}
	same, err := engine.same(ctx, from, target.sql)
	if err != nil {
		return plan, fmt.Errorf("compare the databases: %w", err)
	}
	into := scope.Schema
	if scope.Target != "" && scope.Target != into {
		if _, ok := engine.(swapper); !ok {
			return plan, fmt.Errorf("%w: the schema keeps its name for this kind of database", ErrUnsupported)
		}
		into = scope.Target
	}
	if same && into == scope.Schema {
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
	defer discard(conn)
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
	if contains(schemas, into) {
		if existing, err = target.dialect.Tables(ctx, to, into); err != nil {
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
	if plan.Blockers, err = engine.blockers(ctx, from, to, set, into, replaced); err != nil {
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

	rows := func(done int, info TableInfo, schema string, write func(statement string) error) error {
		var written int64
		report := func() {
			if options.Progress != nil {
				options.Progress(done, len(set.tables), info.Table.Name, written)
			}
		}
		report()
		info.into = schema
		return source.dumpRows(ctx, from, engine, info, func(statement string, count int) error {
			if err := write(statement); err != nil {
				return fmt.Errorf("write %s: %w", info.Table.Name, err)
			}
			written += int64(count)
			report()
			return nil
		})
	}

	if swapping, ok := engine.(swapper); ok {
		_ = to.Rollback()
		err = swapping.swap(ctx, copyJob{
			from: from, target: target, conn: conn, set: set, into: into, replaced: replaced, dryRun: options.DryRun,
			rows: func(done int, info TableInfo, schema string) error {
				return rows(done, info, schema, func(statement string) error {
					_, err := conn.ExecContext(ctx, statement)
					return err
				})
			},
		})
	} else {
		err = runCopy(ctx, from, to, engine.(txCopier), set, replaced, options.DryRun,
			func(done int, info TableInfo) error {
				return rows(done, info, "", func(statement string) error {
					_, err := to.ExecContext(ctx, statement)
					return err
				})
			})
		if err == nil && !options.DryRun {
			err = commit(to)
		}
	}
	if options.DryRun {
		if err != nil {
			plan.Blockers = append(plan.Blockers, err.Error())
		}
		return plan, ctx.Err()
	}
	if err == nil && options.Progress != nil {
		options.Progress(len(set.tables), len(set.tables), "", 0)
	}
	return plan, err
}

// ownTx begins a transaction on a connection that is thrown away afterwards, so
// that session settings reach no one else.
func ownTx(ctx context.Context, handle *sql.DB, options *sql.TxOptions) (*sql.Tx, func(), error) {
	conn, err := handle.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	tx, err := conn.BeginTx(ctx, options)
	if err != nil {
		discard(conn)
		return nil, nil, err
	}
	return tx, func() {
		_ = tx.Rollback()
		discard(conn)
	}, nil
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

func runCopy(ctx context.Context, from, to *sql.Tx, engine txCopier, set copySet, replaced []Table, dryRun bool, rows func(int, TableInfo) error) error {
	run := func(statements []string) error { return execAll(ctx, to, statements) }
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
	if !dryRun {
		framed, _ := engine.(interface {
			before(TableInfo) []string
			after(TableInfo) []string
		})
		for done, info := range set.tables {
			if framed != nil {
				if err := run(framed.before(info)); err != nil {
					return err
				}
			}
			if err := rows(done, info); err != nil {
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
	if dryRun {
		return nil
	}
	return engine.verify(ctx, to, set)
}

// execAll runs the statements one by one; an error names the one that failed.
func execAll(ctx context.Context, q interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, statements []string) error {
	for _, statement := range statements {
		if _, err := q.ExecContext(ctx, statement); err != nil {
			first, _, _ := strings.Cut(statement, "\n")
			return fmt.Errorf("%s: %w", strings.TrimSuffix(first, " ("), err)
		}
	}
	return nil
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
