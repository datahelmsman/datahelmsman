package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // pure Go driver, registers "sqlite"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// ErrSQLiteDisabled reports that no SQLite directory is configured.
var ErrSQLiteDisabled = errors.New("SQLite is not enabled (DATAHELMSMAN_SQLITE_DIR is not set)")

// ErrPathEscapes reports a file name that leaves the SQLite directory.
var ErrPathEscapes = errors.New("file is outside the SQLite directory")

// AnyDir as the SQLite directory allows any absolute file path. Only the
// single-user desktop edition uses it; a server confines files to one directory.
const AnyDir = "*"

// ResolveSQLitePath maps a relative file name to an absolute path inside dir.
// Names with .. or absolute paths are refused, and symlinks are resolved so a
// link inside the directory cannot lead out of it. The file need not exist
// yet; then its parent directory is checked.
func ResolveSQLitePath(dir, name string) (string, error) {
	if dir == "" {
		return "", ErrSQLiteDisabled
	}
	if dir == AnyDir {
		if !filepath.IsAbs(name) {
			return "", fmt.Errorf("%w: give the full path of the file", ErrPathEscapes)
		}
		return filepath.Clean(name), nil
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("sqlite directory: %w", err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("sqlite directory: %w", err)
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if name == "" || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", ErrPathEscapes
	}
	full := filepath.Join(root, clean)
	resolved, err := filepath.EvalSymlinks(full)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		parent, perr := filepath.EvalSymlinks(filepath.Dir(full))
		if perr != nil {
			return "", fmt.Errorf("sqlite file: %w", perr)
		}
		resolved = filepath.Join(parent, filepath.Base(full))
	default:
		return "", fmt.Errorf("sqlite file: %w", err)
	}
	if resolved != root && !strings.HasPrefix(resolved, root+string(filepath.Separator)) {
		return "", ErrPathEscapes
	}
	return resolved, nil
}

// openSQLite opens the file twice: a handle for normal use (read-only when
// the connection is) and one that can never write, used for user filters.
func openSQLite(name string, opts Options) (main, read *sql.DB, err error) {
	path, err := ResolveSQLitePath(opts.SQLiteDir, name)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("sqlite file: %w", err)
	}
	if info.IsDir() {
		return nil, nil, errors.New("sqlite file is a directory")
	}
	main, err = sqliteHandle(path, opts.ReadOnly)
	if err != nil {
		return nil, nil, err
	}
	if opts.ReadOnly {
		return main, nil, nil
	}
	read, err = sqliteHandle(path, true)
	if err != nil {
		_ = main.Close()
		return nil, nil, err
	}
	return main, read, nil
}

// sqliteHandle builds the DSN itself, never from user text, so no file: URI
// or _pragma tricks are possible. mode=rw never creates a missing file.
func sqliteHandle(path string, readOnly bool) (*sql.DB, error) {
	query := url.Values{}
	query.Set("mode", "rw")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "busy_timeout(5000)")
	if readOnly {
		query.Set("mode", "ro")
		query.Add("_pragma", "query_only(1)")
	} else {
		// Take the write lock when a transaction starts, so a read-then-write
		// transaction cannot fail halfway with SQLITE_BUSY.
		query.Set("_txlock", "immediate")
	}
	dsn := (&url.URL{Scheme: "file", Opaque: pathEscape(path), RawQuery: query.Encode()}).String()
	handle, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	return handle, nil
}

// pathEscape escapes the characters that would end the path part of a file:
// URI.
func pathEscape(path string) string {
	return strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
}

type sqliteDialect struct{}

func (sqliteDialect) Kind() string { return "sqlite" }

func (sqliteDialect) QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (d sqliteDialect) QuoteTable(schema, table string) string {
	return d.QuoteIdent(schema) + "." + d.QuoteIdent(table)
}

func (sqliteDialect) Page(limit, offset int, _ bool) string {
	return fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
}

func (sqliteDialect) CheckOptions() sqlcheck.Options { return sqlcheck.Options{} }

func (sqliteDialect) Placeholder(int) string { return "?" }

func (sqliteDialect) LockSuffix() string { return "" }

func (sqliteDialect) ColumnTypes() []string {
	return []string{"integer", "int", "bigint", "smallint", "text", "varchar", "char", "real", "float", "double", "double precision",
		"numeric", "decimal", "boolean", "date", "datetime", "timestamp", "blob", "json"}
}

func (sqliteDialect) DefaultExpressions() []string {
	return []string{"CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME", "TRUE", "FALSE", "NULL"}
}

func (d sqliteDialect) ColumnDDL(column ColumnSpec, soleKey bool) (string, bool, error) {
	name := d.QuoteIdent(column.Name)
	if column.AutoIncrement {
		base := strings.ToLower(column.Type)
		if !column.PK || !soleKey || (base != "integer" && base != "int") {
			return "", false, fmt.Errorf("%w: auto increment needs a single integer primary key column", ErrBadSpec)
		}
		// Only this exact spelling makes the column an alias of the rowid.
		return name + " INTEGER PRIMARY KEY AUTOINCREMENT", true, nil
	}
	line := name + " " + column.Type
	if column.NotNull || column.PK {
		line += " NOT NULL"
	}
	if column.Default != "" {
		line += " DEFAULT " + column.Default
	}
	return line, false, nil
}

func (sqliteDialect) Schemas(context.Context, Querier) ([]string, error) {
	return []string{"main"}, nil
}

func (sqliteDialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	if schema != "main" {
		return nil, fmt.Errorf("%w: schema %q", ErrNotFound, schema)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name, type FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []Table
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return nil, fmt.Errorf("scan table: %w", err)
		}
		tables = append(tables, Table{Schema: schema, Name: name, View: kind == "view", Kind: kind})
	}
	return tables, rows.Err()
}

// pragma runs a table-valued PRAGMA. The name comes from the catalog, and
// quoting it keeps odd names harmless.
func (d sqliteDialect) pragma(ctx context.Context, q Querier, name, argument string) (*sql.Rows, error) {
	return q.QueryContext(ctx, "PRAGMA main."+name+"("+d.QuoteIdent(argument)+")")
}

func (d sqliteDialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	rows, err := d.pragma(ctx, q, "table_info", table.Name)
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []Column
	for rows.Next() {
		var (
			cid        int
			name, kind string
			notNull    int
			dflt       sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &kind, &notNull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("scan column: %w", err)
		}
		column := Column{Name: name, Type: kind, Nullable: notNull == 0 && pk == 0, PK: pk}
		if dflt.Valid {
			value := dflt.String
			column.Default = &value
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func (d sqliteDialect) Indexes(ctx context.Context, q Querier, table Table) ([]Index, error) {
	rows, err := d.pragma(ctx, q, "index_list", table.Name)
	if err != nil {
		return nil, fmt.Errorf("indexes: %w", err)
	}
	type entry struct {
		name   string
		unique bool
	}
	var entries []entry
	for rows.Next() {
		var (
			seq, unique, partial int
			name, origin         string
		)
		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan index: %w", err)
		}
		entries = append(entries, entry{name, unique == 1})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	var indexes []Index
	for _, e := range entries {
		columns, err := d.indexColumns(ctx, q, e.name)
		if err != nil {
			return nil, err
		}
		indexes = append(indexes, Index{Name: e.name, Unique: e.unique, Definition: "(" + strings.Join(columns, ", ") + ")"})
	}
	return indexes, nil
}

func (d sqliteDialect) indexColumns(ctx context.Context, q Querier, index string) ([]string, error) {
	rows, err := d.pragma(ctx, q, "index_info", index)
	if err != nil {
		return nil, fmt.Errorf("index columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []string
	for rows.Next() {
		var (
			seq, cid int
			name     sql.NullString
		)
		if err := rows.Scan(&seq, &cid, &name); err != nil {
			return nil, fmt.Errorf("scan index column: %w", err)
		}
		columns = append(columns, name.String) // NULL for expression indexes
	}
	return columns, rows.Err()
}

func (d sqliteDialect) ForeignKeys(ctx context.Context, q Querier, table Table) ([]ForeignKey, error) {
	rows, err := d.pragma(ctx, q, "foreign_key_list", table.Name)
	if err != nil {
		return nil, fmt.Errorf("foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []ForeignKey
	lastID := -1
	for rows.Next() {
		var (
			id, seq                        int
			target, from                   string
			to                             sql.NullString
			onUpdate, onDelete, matchValue string
		)
		if err := rows.Scan(&id, &seq, &target, &from, &to, &onUpdate, &onDelete, &matchValue); err != nil {
			return nil, fmt.Errorf("scan foreign key: %w", err)
		}
		if id != lastID {
			keys = append(keys, ForeignKey{Name: fmt.Sprintf("fk_%d", id), RefSchema: table.Schema, RefTable: target})
			lastID = id
		}
		key := &keys[len(keys)-1]
		key.Columns = append(key.Columns, from)
		if to.Valid {
			key.RefColumns = append(key.RefColumns, to.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close() // before the next query: one connection may serve both
	for index := range keys {
		key := &keys[index]
		if len(key.RefColumns) == 0 { // REFERENCES t without columns means t's primary key
			if target, err := d.Columns(ctx, q, Table{Schema: key.RefSchema, Name: key.RefTable}); err == nil {
				for position := 1; ; position++ {
					found := false
					for _, column := range target {
						if column.PK == position {
							key.RefColumns, found = append(key.RefColumns, column.Name), true
						}
					}
					if !found {
						break
					}
				}
			}
		}
		referenced := "(primary key)"
		if len(key.RefColumns) > 0 {
			referenced = "(" + strings.Join(key.RefColumns, ", ") + ")"
		}
		key.Definition = fmt.Sprintf("(%s) → %s%s", strings.Join(key.Columns, ", "), key.RefTable, referenced)
	}
	return keys, nil
}

func (d sqliteDialect) Definition(ctx context.Context, q Querier, info TableInfo) (string, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT sql FROM sqlite_master WHERE tbl_name = ? AND sql IS NOT NULL ORDER BY type = 'table' DESC, type = 'view' DESC, name`, info.Table.Name)
	if err != nil {
		return "", fmt.Errorf("definition: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out strings.Builder
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			return "", fmt.Errorf("scan definition: %w", err)
		}
		out.WriteString(statement + ";\n")
	}
	return out.String(), rows.Err()
}
