package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// Console limits.
const (
	MaxConsoleRows       = 500
	maxConsoleStatements = 100
	consoleTimeout       = 60 * time.Second
)

var (
	// ErrBadSQL reports a script that cannot even be split into statements.
	ErrBadSQL = errors.New("invalid SQL")
	// ErrForbidden reports a statement the connection's mode does not allow.
	ErrForbidden = errors.New("not allowed")
	// ErrNeedsConfirmation reports dangerous statements that need an explicit
	// second request; the warnings are in the result.
	ErrNeedsConfirmation = errors.New("confirmation required")
)

// ConsoleRequest is one run of the SQL console.
type ConsoleRequest struct {
	SQL string
	// Confirmed acknowledges the warnings of a previous attempt.
	Confirmed bool
	// CheckOnly asks the server to parse each statement without running it.
	CheckOnly bool
	// ReadOnly allows only statements that read, and runs them where the
	// engine cannot write.
	ReadOnly bool
	// NoDelete refuses DELETE, DROP and TRUNCATE.
	NoDelete bool
	// Explain shows the engine's plan for the single SELECT in SQL instead of
	// running it. The plan is the estimate; the statement is not executed.
	Explain bool
}

// explainPrefix turns a SELECT into the statement that prints its plan.
func (d *DB) explainPrefix() (string, bool) {
	switch d.dialect.Kind() {
	case "postgres", "mysql", "mariadb", "clickhouse":
		return "EXPLAIN ", true
	case "sqlite":
		return "EXPLAIN QUERY PLAN ", true
	}
	return "", false // SQL Server needs a session setting around the statement
}

// StatementResult is the outcome of one statement.
type StatementResult struct {
	Text string
	Kind string
	// Warnings are the classifier's remarks on this statement.
	Warnings []string
	// Columns and Rows hold a result set; HasRows tells it apart from a
	// statement that returned nothing.
	Columns   []Column
	Rows      [][]Cell
	HasRows   bool
	Truncated bool
	// Affected is the number of rows a write changed, -1 if unknown.
	Affected int64
	Elapsed  time.Duration
	// Checked is true when the server accepted the statement in check mode.
	Checked bool
	// Err is the server's message when the statement failed.
	Err string
}

// ConsoleResult is the outcome of a run.
type ConsoleResult struct {
	Results []StatementResult
	// Warnings collects the warnings of all statements, for the confirmation
	// page.
	Warnings []string
}

// runner is what *sql.Conn and *sql.Tx have in common.
type runner interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Console splits the script, checks it against the connection's mode, asks
// for confirmation when something dangerous is in it, and runs the
// statements one after the other on a private connection. It stops at the
// first failing statement.
func (d *DB) Console(ctx context.Context, request ConsoleRequest) (ConsoleResult, error) {
	statements, err := sqlcheck.Split(request.SQL, d.dialect.CheckOptions())
	if err != nil {
		return ConsoleResult{}, fmt.Errorf("%w: %w", ErrBadSQL, err)
	}
	switch {
	case len(statements) == 0:
		return ConsoleResult{}, fmt.Errorf("%w: nothing to run", ErrBadSQL)
	case len(statements) > maxConsoleStatements:
		return ConsoleResult{}, fmt.Errorf("%w: at most %d statements per run", ErrBadSQL, maxConsoleStatements)
	}
	if request.Explain {
		prefix, ok := d.explainPrefix()
		switch {
		case !ok:
			return ConsoleResult{}, fmt.Errorf("%w: showing a plan is not supported for %s", ErrBadSQL, d.dialect.Kind())
		case len(statements) != 1 || statements[0].Kind != sqlcheck.KindSelect:
			return ConsoleResult{}, fmt.Errorf("%w: explain needs exactly one SELECT statement", ErrBadSQL)
		}
		statements[0].Text, statements[0].Kind, statements[0].Warnings = prefix+statements[0].Text, sqlcheck.KindExplain, nil
	}
	readOnly := request.ReadOnly || d.denyWrites
	var out ConsoleResult
	for index, statement := range statements {
		if readOnly && !statement.Kind.ReadOnly() {
			return ConsoleResult{}, fmt.Errorf("%w: statement %d is a %s statement, but this connection is read-only", ErrForbidden, index+1, statement.Kind)
		}
		if reason := d.restricted(statement); reason != "" {
			return ConsoleResult{}, fmt.Errorf("%w: statement %d: %s", ErrForbidden, index+1, reason)
		}
		if request.NoDelete && forbidsDelete(statement) {
			return ConsoleResult{}, fmt.Errorf("%w: statement %d removes data, which is disabled", ErrForbidden, index+1)
		}
		out.Warnings = append(out.Warnings, statement.Warnings...)
	}
	if len(out.Warnings) > 0 && !request.Confirmed && !request.CheckOnly {
		return out, ErrNeedsConfirmation
	}

	ctx, cancel := context.WithTimeout(ctx, consoleTimeout)
	defer cancel()
	handle := d.sql
	if readOnly && d.read != nil {
		handle = d.read
	}
	conn, err := handle.Conn(ctx)
	if err != nil {
		return ConsoleResult{}, fmt.Errorf("console connection: %w", err)
	}
	defer discard(conn)

	var run runner = conn
	if readOnly {
		tx, err := conn.BeginTx(ctx, d.readOnlyTx(sql.LevelDefault))
		if err != nil {
			return ConsoleResult{}, fmt.Errorf("begin read-only transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		run = tx
	}

	if request.CheckOnly {
		for _, statement := range statements {
			result := StatementResult{Text: statement.Text, Kind: statement.Kind.String(), Warnings: statement.Warnings, Affected: -1}
			if err := d.checkSyntax(ctx, conn, statement.Text); err != nil {
				result.Err = err.Error()
			} else {
				result.Checked = true
			}
			out.Results = append(out.Results, result)
		}
		return out, nil
	}

	// Syntax errors are reported before anything runs. Checking stops at the
	// first statement that can change what later ones refer to (DDL,
	// transactions, session settings): those cannot be judged in advance.
	for _, statement := range statements {
		if changesContext(statement.Kind) {
			break
		}
		if err := d.checkSyntax(ctx, conn, statement.Text); err != nil {
			result := StatementResult{Text: statement.Text, Kind: statement.Kind.String(), Affected: -1, Err: err.Error()}
			out.Results = []StatementResult{result}
			return out, nil
		}
	}
	for _, statement := range statements {
		result := execute(ctx, run, statement)
		out.Results = append(out.Results, result)
		if result.Err != "" {
			break
		}
	}
	return out, nil
}

func changesContext(kind sqlcheck.StatementKind) bool {
	return kind == sqlcheck.KindDDL || kind == sqlcheck.KindTx || kind == sqlcheck.KindSession
}

func forbidsDelete(statement sqlcheck.Statement) bool {
	if statement.Kind == sqlcheck.KindDelete {
		return true
	}
	first, _, _ := strings.Cut(strings.TrimSpace(statement.Text), " ")
	switch strings.ToUpper(first) {
	case "DROP", "TRUNCATE":
		return true
	case "ALTER":
		// ALTER TABLE t DROP COLUMN / PARTITION removes data as well.
		for _, word := range strings.FieldsFunc(strings.ToUpper(statement.Text), func(r rune) bool {
			return r != '_' && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
		}) {
			if word == "DROP" {
				return true
			}
		}
	}
	return false
}

// checkSyntax asks the server to parse a statement without running it.
// Errors that only say the engine cannot prepare this kind of statement are
// not syntax errors and are ignored.
func (d *DB) checkSyntax(ctx context.Context, conn *sql.Conn, text string) error {
	if custom, ok := d.dialect.(interface {
		checkSyntax(context.Context, *sql.Conn, string) error
	}); ok {
		return custom.checkSyntax(ctx, conn, text)
	}
	prepared, err := conn.PrepareContext(ctx, text)
	if err != nil {
		if skipper, ok := d.dialect.(interface{ skipSyntaxError(error) bool }); ok && skipper.skipSyntaxError(err) {
			return nil
		}
		return err
	}
	return prepared.Close()
}

// discard rolls back anything left open and throws the connection away, so
// session settings (SET search_path, an open BEGIN) cannot leak to the next
// user of the pool.
func discard(conn *sql.Conn) {
	rollback, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = conn.ExecContext(rollback, "ROLLBACK")
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

func execute(ctx context.Context, run runner, statement sqlcheck.Statement) (result StatementResult) {
	result = StatementResult{Text: statement.Text, Kind: statement.Kind.String(), Warnings: statement.Warnings, Affected: -1}
	started := time.Now()
	defer func() { result.Elapsed = time.Since(started) }()
	if statement.Kind.ReturnsRows() || statement.Returning {
		rows, err := run.QueryContext(ctx, statement.Text)
		if err != nil {
			result.Err = err.Error()
			return result
		}
		defer func() { _ = rows.Close() }()
		names, err := rows.Columns()
		if err != nil {
			result.Err = err.Error()
			return result
		}
		types, _ := rows.ColumnTypes()
		for index, name := range names {
			column := Column{Name: name}
			if index < len(types) {
				column.Type = types[index].DatabaseTypeName()
			}
			result.Columns = append(result.Columns, column)
		}
		result.HasRows = len(names) > 0
		for rows.Next() {
			if len(result.Rows) >= MaxConsoleRows {
				result.Truncated = true
				break
			}
			values := make([]any, len(names))
			pointers := make([]any, len(names))
			for index := range values {
				pointers[index] = &values[index]
			}
			if err := rows.Scan(pointers...); err != nil {
				result.Err = err.Error()
				return result
			}
			cells := make([]Cell, len(values))
			for index, value := range values {
				cells[index] = FormatCell(value)
			}
			result.Rows = append(result.Rows, cells)
		}
		if err := rows.Err(); err != nil {
			result.Err = err.Error()
		}
		return result
	}
	outcome, err := run.ExecContext(ctx, statement.Text)
	if err != nil {
		result.Err = err.Error()
		return result
	}
	if affected, err := outcome.RowsAffected(); err == nil {
		result.Affected = affected
	}
	return result
}

// restricted refuses statements that would reach beyond the database itself.
// SQLite runs inside this process, so ATTACH and VACUUM INTO could open or
// write any file the service can; other engines enforce their own privileges.
func (d *DB) restricted(statement sqlcheck.Statement) string {
	if d.dialect.Kind() != "sqlite" || len(statement.Keywords) == 0 {
		return ""
	}
	switch statement.Keywords[0] {
	case "ATTACH", "DETACH":
		return "ATTACH and DETACH are disabled: a database may only use its own file"
	case "VACUUM":
		for _, word := range statement.Keywords {
			if word == "INTO" {
				return "VACUUM INTO is disabled: it would write a file outside the managed directory"
			}
		}
	}
	return ""
}
