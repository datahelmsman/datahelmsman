package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"

	exasol "github.com/exasol/exasol-driver-go" // pure Go, over websockets

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// exasolParse validates exasol://user:password@host[:8563][/schema]
// [?tls=false&skip_verify=true] and returns the driver's DSN. Certificates
// are verified unless skip_verify is given; Exasol servers usually have a
// self-signed one. The driver cannot dial through a tunnel.
func exasolParse(uri string) (string, error) {
	parsed, err := safeurl.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("exasol uri: %w", err)
	}
	if parsed.Scheme != "exasol" {
		return "", fmt.Errorf("exasol uri must start with exasol://")
	}
	if parsed.Hostname() == "" {
		return "", fmt.Errorf("exasol uri needs a host")
	}
	encrypt, verify := true, true
	for key, values := range parsed.Query() {
		value := strings.ToLower(values[len(values)-1])
		switch key {
		case "tls":
			encrypt = value != "false"
		case "skip_verify":
			verify = value != "true"
		default:
			return "", fmt.Errorf("exasol uri: option %q is not allowed", key)
		}
	}
	port := 8563
	if p := parsed.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil {
			return "", fmt.Errorf("exasol uri: bad port")
		}
	}
	password, _ := parsed.User.Password()
	builder := exasol.NewConfig(parsed.User.Username(), password).Host(parsed.Hostname()).Port(port).Autocommit(true).Encryption(encrypt).ValidateServerCertificate(verify && encrypt).ClientName("DataHelmsman")
	if schema := strings.TrimPrefix(parsed.Path, "/"); schema != "" {
		builder = builder.Schema(schema)
	}
	return builder.String(), nil
}

func openExasol(uri string) (*sql.DB, error) {
	dsn, err := exasolParse(uri)
	if err != nil {
		return nil, err
	}
	inner, err := exasol.ExasolDriver{}.OpenConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open exasol: %w", err)
	}
	return sql.OpenDB(exasolConnector{inner}), nil
}

// exasolConnector hides transactions from database/sql. The driver refuses
// BEGIN while autocommit is on, and with autocommit off every plain query
// would leave a transaction open whose snapshot goes stale. So statements
// commit as they run and a "transaction" only groups them: there is no
// rollback, which the callers' read-only guard and the console's
// confirmation already allow for.
type exasolConnector struct{ driver.Connector }

func (c exasolConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return exasolConn{conn}, nil
}

type exasolConn struct{ driver.Conn }

type exasolTx struct{}

func (exasolTx) Commit() error   { return nil }
func (exasolTx) Rollback() error { return nil }

func (exasolConn) Begin() (driver.Tx, error) { return exasolTx{}, nil }

func (exasolConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return exasolTx{}, nil
}

func (c exasolConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c exasolConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c exasolConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

// exasolDialect serves Exasol through its EXA_ALL_* system views. There are
// no indexes to show (Exasol makes them itself) and no dump; the definition
// is rebuilt from the structure.
type exasolDialect struct{}

func (exasolDialect) Kind() string { return "exasol" }

// noTransactions marks that statements commit as they run (see exasolConnector).
func (exasolDialect) noTransactions() {}

func (exasolDialect) QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (d exasolDialect) QuoteTable(schema, table string) string {
	return d.QuoteIdent(schema) + "." + d.QuoteIdent(table)
}

// Page: Exasol refuses OFFSET without ORDER BY, so an unordered page is
// ordered by the first column.
func (exasolDialect) Page(limit, offset int, ordered bool) string {
	if offset == 0 {
		return fmt.Sprintf(" LIMIT %d", limit)
	}
	if !ordered {
		return fmt.Sprintf(" ORDER BY 1 LIMIT %d OFFSET %d", limit, offset)
	}
	return fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
}

func (exasolDialect) CheckOptions() sqlcheck.Options { return sqlcheck.Options{} }
func (exasolDialect) Placeholder(int) string         { return "?" }
func (exasolDialect) LockSuffix() string             { return "" }

// noReadOnlyTx: statements are classified before they run.
func (exasolDialect) noReadOnlyTx() {}

func (exasolDialect) ColumnTypes() []string {
	return []string{"decimal", "double precision", "boolean", "varchar", "char", "date", "timestamp", "timestamp with local time zone", "interval day to second", "interval year to month", "geometry", "hashtype"}
}

func (exasolDialect) typeAliases() map[string]string {
	return map[string]string{"int": "decimal", "integer": "decimal", "bigint": "decimal", "text": "varchar", "double": "double precision", "bool": "boolean", "datetime": "timestamp"}
}

func (exasolDialect) DefaultExpressions() []string {
	return []string{"CURRENT_TIMESTAMP", "CURRENT_DATE", "SYSDATE", "NULL"}
}

func (d exasolDialect) ColumnDDL(column ColumnSpec, _ bool) (string, bool, error) {
	line := d.QuoteIdent(column.Name) + " " + strings.ToUpper(column.Type)
	if column.AutoIncrement {
		line += " IDENTITY"
	}
	if column.Default != "" {
		line += " DEFAULT " + column.Default
	}
	if column.NotNull {
		line += " NOT NULL"
	}
	return line, false, nil
}

func (exasolDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT schema_name FROM exa_all_schemas WHERE schema_name NOT IN ('SYS', 'EXA_STATISTICS') ORDER BY schema_name`)
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var schemas []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan schema: %w", err)
		}
		schemas = append(schemas, name)
	}
	return schemas, rows.Err()
}

func (exasolDialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	rows, err := q.QueryContext(ctx, `SELECT table_name, 0 FROM exa_all_tables WHERE table_schema = ?
		UNION ALL SELECT view_name, 1 FROM exa_all_views WHERE view_schema = ? ORDER BY 1`, schema, schema)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []Table
	for rows.Next() {
		var name string
		var view int
		if err := rows.Scan(&name, &view); err != nil {
			return nil, fmt.Errorf("scan table: %w", err)
		}
		table := Table{Schema: schema, Name: name, Kind: "table", View: view == 1}
		if table.View {
			table.Kind = "view"
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func (exasolDialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	rows, err := q.QueryContext(ctx, `SELECT column_name, column_type, column_is_nullable, column_default
		FROM exa_all_columns WHERE column_schema = ? AND column_object_type = ? AND column_table = ? ORDER BY column_ordinal_position`,
		table.Schema, map[bool]string{false: "TABLE", true: "VIEW"}[table.View], table.Name)
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	var columns []Column
	for rows.Next() {
		var column Column
		var nullable bool
		var def sql.NullString
		if err := rows.Scan(&column.Name, &column.Type, &nullable, &def); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan column: %w", err)
		}
		column.Nullable = nullable
		if def.Valid && def.String != "" {
			column.Default = &def.String
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	keys, err := q.QueryContext(ctx, `SELECT column_name, ordinal_position FROM exa_all_constraint_columns
		WHERE constraint_schema = ? AND constraint_table = ? AND constraint_type = 'PRIMARY KEY'`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("primary key: %w", err)
	}
	defer func() { _ = keys.Close() }()
	for keys.Next() {
		var name string
		var position int
		if err := keys.Scan(&name, &position); err != nil {
			return nil, fmt.Errorf("scan key: %w", err)
		}
		for i := range columns {
			if columns[i].Name == name {
				columns[i].PK = position
			}
		}
	}
	return columns, keys.Err()
}

func (exasolDialect) Indexes(context.Context, Querier, Table) ([]Index, error) { return nil, nil }

func (exasolDialect) ForeignKeys(context.Context, Querier, Table) ([]ForeignKey, error) {
	return nil, nil
}

func (d exasolDialect) Definition(ctx context.Context, q Querier, info TableInfo) (string, error) {
	if info.Table.View {
		var text string
		if err := q.QueryRowContext(ctx, `SELECT view_text FROM exa_all_views WHERE view_schema = ? AND view_name = ?`, info.Table.Schema, info.Table.Name).Scan(&text); err != nil {
			return "", fmt.Errorf("view definition: %w", err)
		}
		return strings.TrimSpace(text), nil
	}
	lines := make([]string, 0, len(info.Columns)+1)
	var key []string
	for _, column := range info.Columns {
		line := "  " + d.QuoteIdent(column.Name) + " " + column.Type
		if column.Default != nil {
			line += " DEFAULT " + *column.Default
		}
		if !column.Nullable {
			line += " NOT NULL"
		}
		lines = append(lines, line)
		if column.PK > 0 {
			key = append(key, d.QuoteIdent(column.Name))
		}
	}
	if len(key) > 0 {
		lines = append(lines, "  PRIMARY KEY ("+strings.Join(key, ", ")+")")
	}
	return "CREATE TABLE " + d.QuoteTable(info.Table.Schema, info.Table.Name) + " (\n" + strings.Join(lines, ",\n") + "\n);", nil
}
