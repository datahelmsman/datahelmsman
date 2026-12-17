package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// ErrUnsupportedKind reports an engine without a dialect.
var ErrUnsupportedKind = errors.New("unsupported database kind")

// Table is a table or view as listed in the explorer.
type Table struct {
	Schema string
	Name   string
	View   bool
	// Kind refines View: "table", "view", "matview", "foreign" or
	// "partitioned"; empty means "table".
	Kind string
}

// Querier is the read side shared by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Dialect holds everything that differs between engines.
type Dialect interface {
	// Kind is the connection kind this dialect serves.
	Kind() string
	// QuoteIdent quotes an identifier for use in SQL text.
	QuoteIdent(name string) string
	// QuoteTable quotes a schema qualified table name.
	QuoteTable(schema, table string) string
	// Page returns the suffix that limits a query to one page. ordered tells
	// whether the query has an ORDER BY (SQL Server requires one).
	Page(limit, offset int, ordered bool) string
	// CheckOptions selects the quoting rules for sqlcheck.
	CheckOptions() sqlcheck.Options
	// Placeholder returns the parameter marker for the n-th (1-based) argument.
	Placeholder(n int) string
	// LockSuffix is appended to a SELECT to lock the rows until the end of
	// the transaction; empty when the engine locks the whole database anyway.
	LockSuffix() string

	// Schemas lists the schemas (SQLite: only "main").
	Schemas(ctx context.Context, q Querier) ([]string, error)
	// Tables lists tables and views of one schema, sorted by name.
	Tables(ctx context.Context, q Querier, schema string) ([]Table, error)
	// Columns lists the columns of an existing table or view.
	Columns(ctx context.Context, q Querier, table Table) ([]Column, error)
	// Indexes lists the indexes of a table.
	Indexes(ctx context.Context, q Querier, table Table) ([]Index, error)
	// ForeignKeys lists the foreign keys of a table.
	ForeignKeys(ctx context.Context, q Querier, table Table) ([]ForeignKey, error)
	// ColumnTypes lists the base types the table editor offers and accepts.
	ColumnTypes() []string
	// DefaultExpressions lists the function-like defaults the editor accepts
	// besides numbers and quoted text.
	DefaultExpressions() []string
	// ColumnDDL renders one column definition. autoIncrement and key are
	// resolved by the dialect because the syntax differs per engine; inlineKey
	// reports that the column already declares the primary key.
	ColumnDDL(column ColumnSpec, soleKey bool) (ddl string, inlineKey bool, err error)
	// Definition returns SQL that recreates the table and its indexes.
	Definition(ctx context.Context, q Querier, info TableInfo) (string, error)
}

// DB is an open connection to one SQL server or file.
type DB struct {
	sql     *sql.DB
	read    *sql.DB // optional handle that cannot write; nil means use a read-only transaction
	dialect Dialect
	// denyWrites refuses every write made through this package.
	denyWrites bool
	// noReadTx is set for servers that refuse read-only transactions
	// although they speak MySQL (TiDB).
	noReadTx bool
}

// maxOpenConns bounds the sessions DataHelmsman holds per SQL connection.
const maxOpenConns = 10

// Options controls how a connection is opened.
type Options struct {
	// ReadOnly makes the connection refuse writes where the engine allows it.
	ReadOnly bool
	// SQLiteDir confines SQLite file names; required for the sqlite kind.
	SQLiteDir string
	// Dial, when set, opens the network connections (SSH tunnel). It is
	// ignored by SQLite, which has no network.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Open connects according to kind and checks the server answers.
func Open(ctx context.Context, kind, target string, opts Options) (*DB, error) {
	db := &DB{denyWrites: opts.ReadOnly}
	var err error
	switch kind {
	case "sqlite":
		db.dialect = sqliteDialect{}
		db.sql, db.read, err = openSQLite(target, opts)
	case "postgres":
		db.dialect = postgresDialect{}
		db.sql, err = openPostgres(target, opts)
	case "questdb":
		db.dialect = questdbDialect{}
		db.sql, err = openPostgres(target, opts)
	case "h2":
		db.dialect = h2Dialect{}
		db.sql, err = openPostgres(target, opts)
	case "mysql", "mariadb":
		db.dialect = mysqlDialect{maria: kind == "mariadb"}
		db.sql, err = openMySQL(target, opts, kind == "mariadb")
	case "mssql":
		db.dialect = mssqlDialect{}
		db.sql, err = openMSSQL(target, opts)
	case "exasol":
		db.dialect = exasolDialect{}
		db.sql, err = openExasol(target)
	case "firebird":
		db.dialect = firebirdDialect{}
		db.sql, err = openFirebird(target, opts)
	case "libsql":
		db.dialect = sqliteDialect{}
		db.noReadTx = true
		db.sql, err = openLibSQL(target)
	case "oracle":
		db.dialect = oracleDialect{}
		db.sql, err = openOracle(target, opts)
	case "clickhouse":
		db.dialect = clickhouseDialect{}
		db.sql, err = openClickHouse(target, opts)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedKind, kind)
	}
	if err != nil {
		return nil, err
	}
	db.sql.SetConnMaxLifetime(30 * time.Minute)
	// A page makes a handful of queries; an unbounded pool lets one busy
	// connection open as many sessions as the server allows.
	db.sql.SetMaxOpenConns(maxOpenConns)
	db.sql.SetMaxIdleConns(maxOpenConns / 2)
	ping, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.sql.PingContext(ping); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	if kind == "mysql" {
		var version string
		if db.sql.QueryRowContext(ping, "SELECT VERSION()").Scan(&version) == nil && strings.Contains(version, "TiDB") {
			db.noReadTx = true
		}
	}
	return db, nil
}

// Close releases the connection pools.
func (d *DB) Close() error {
	err := d.sql.Close()
	if d.read != nil {
		err = errors.Join(err, d.read.Close())
	}
	return err
}

// Ping verifies the server still answers.
func (d *DB) Ping(ctx context.Context) error { return d.sql.PingContext(ctx) }

// Dialect returns the engine dialect.
func (d *DB) Dialect() Dialect { return d.dialect }

// Schemas lists the schemas.
func (d *DB) Schemas(ctx context.Context) ([]string, error) { return d.dialect.Schemas(ctx, d.sql) }

// Tables lists tables and views of a schema.
func (d *DB) Tables(ctx context.Context, schema string) ([]Table, error) {
	return d.dialect.Tables(ctx, d.sql, schema)
}

// Describe returns columns, indexes, foreign keys and DDL of a table or view.
func (d *DB) Describe(ctx context.Context, schema, table string) (TableInfo, error) {
	return d.info(ctx, schema, table, true)
}

// info resolves a table by name against the catalog, which also validates the
// identifiers before they are ever put into SQL text.
func (d *DB) info(ctx context.Context, schema, table string, full bool) (TableInfo, error) {
	tables, err := d.dialect.Tables(ctx, d.sql, schema)
	if err != nil {
		return TableInfo{}, err
	}
	var info TableInfo
	found := false
	for _, candidate := range tables {
		if candidate.Name == table {
			info.Table, found = candidate, true
			break
		}
	}
	if !found {
		return TableInfo{}, fmt.Errorf("%w: table %q", ErrNotFound, table)
	}
	if info.Columns, err = d.dialect.Columns(ctx, d.sql, info.Table); err != nil {
		return TableInfo{}, err
	}
	if !full {
		return info, nil
	}
	if info.Indexes, err = d.dialect.Indexes(ctx, d.sql, info.Table); err != nil {
		return TableInfo{}, err
	}
	if info.ForeignKeys, err = d.dialect.ForeignKeys(ctx, d.sql, info.Table); err != nil {
		return TableInfo{}, err
	}
	info.DDL, err = d.dialect.Definition(ctx, d.sql, info)
	return info, err
}

// readOnly runs fn where the engine cannot write: on a handle opened
// read-only, or inside a read-only transaction that is always rolled back.
func (d *DB) readOnly(ctx context.Context, fn func(Querier) error) error {
	if d.read != nil {
		return fn(d.read)
	}
	tx, err := d.sql.BeginTx(ctx, d.readOnlyTx(sql.LevelDefault))
	if err != nil {
		return fmt.Errorf("begin read-only transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return fn(tx)
}

// transactional reports whether a failed multi-statement operation can be
// rolled back. Exasol's driver commits every statement as it runs.
func (d *DB) transactional() bool {
	_, no := d.dialect.(interface{ noTransactions() })
	return !no
}

// readOnlyTx returns the transaction options for reading. Engines without
// read-only transactions (SQL Server) get an ordinary one; callers always
// roll it back, and write statements are refused before they get that far.
func (d *DB) readOnlyTx(isolation sql.IsolationLevel) *sql.TxOptions {
	_, unsupported := d.dialect.(interface{ noReadOnlyTx() })
	return &sql.TxOptions{ReadOnly: !unsupported && !d.noReadTx, Isolation: isolation}
}

// ValidateTarget checks a connection location for kinds with rules beyond
// plain syntax, so a bad URI is refused when it is saved, not when used.
func ValidateTarget(kind, target string) error {
	switch kind {
	case "postgres", "questdb", "h2":
		_, err := pgxParse(target, false)
		return err
	case "mysql", "mariadb":
		_, err := mysqlParse(target, false, kind == "mariadb")
		return err
	case "exasol":
		_, err := exasolParse(target)
		return err
	case "firebird":
		_, err := firebirdParse(target)
		return err
	case "libsql":
		_, _, _, err := libsqlParse(target)
		return err
	case "oracle":
		_, err := oracleParse(target)
		return err
	case "mssql":
		_, err := mssqlParse(target)
		return err
	case "clickhouse":
		_, err := clickhouseParse(target, false, nil)
		return err
	}
	return nil
}

// KindHasDatabases reports whether servers of this kind host several
// databases that can be listed, created and dropped.
func KindHasDatabases(kind string) bool {
	return kind == "postgres" || kind == "mysql" || kind == "mariadb" || kind == "mssql"
}
