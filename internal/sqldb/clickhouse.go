package sqldb

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2" // pure Go driver

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// clickhouseParse reads clickhouse://user:password@host:9000/database
// ?secure=true&skip_verify=true. ClickHouse is an analytical engine: rows are
// browsed, queried and exported; the table grid never edits them because a
// ClickHouse "primary key" does not identify a row.
func clickhouseParse(uri string, readOnly bool, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*clickhouse.Options, error) {
	parsed, err := safeurl.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("clickhouse uri: %w", err)
	}
	if parsed.Scheme != "clickhouse" {
		return nil, fmt.Errorf("clickhouse uri must start with clickhouse://")
	}
	if parsed.Hostname() == "" {
		return nil, fmt.Errorf("clickhouse uri needs a host")
	}
	secure, skipVerify := false, false
	for key, values := range parsed.Query() {
		value := values[len(values)-1] == "true"
		switch key {
		case "secure":
			secure = value
		case "skip_verify":
			skipVerify = value
		default:
			return nil, fmt.Errorf("clickhouse uri: option %q is not allowed", key)
		}
	}
	port := parsed.Port()
	if port == "" {
		port = "9000"
		if secure {
			port = "9440"
		}
	}
	password, _ := parsed.User.Password()
	user := parsed.User.Username()
	if user == "" {
		user = "default"
	}
	options := &clickhouse.Options{
		Addr: []string{net.JoinHostPort(parsed.Hostname(), port)},
		Auth: clickhouse.Auth{Database: strings.TrimPrefix(parsed.Path, "/"), Username: user, Password: password},
		Settings: clickhouse.Settings{
			"max_execution_time": 300, "max_result_rows": 0,
		},
		DialTimeout: 10 * time.Second,
	}
	if readOnly {
		options.Settings["readonly"] = 1
	}
	if secure {
		options.TLS = &tls.Config{InsecureSkipVerify: skipVerify, ServerName: parsed.Hostname()} //nolint:gosec // the user asked for skip_verify
	}
	if dial != nil {
		options.DialContext = func(ctx context.Context, addr string) (net.Conn, error) { return dial(ctx, "tcp", addr) }
	}
	return options, nil
}

func openClickHouse(uri string, opts Options) (*sql.DB, error) {
	options, err := clickhouseParse(uri, opts.ReadOnly, opts.Dial)
	if err != nil {
		return nil, err
	}
	return clickhouse.OpenDB(options), nil
}

type clickhouseDialect struct{}

func (clickhouseDialect) Kind() string { return "clickhouse" }

func (clickhouseDialect) QuoteIdent(name string) string {
	return "`" + strings.NewReplacer("\\", "\\\\", "`", "\\`").Replace(name) + "`"
}

func (d clickhouseDialect) QuoteTable(schema, table string) string {
	return d.QuoteIdent(schema) + "." + d.QuoteIdent(table)
}

func (clickhouseDialect) Page(limit, offset int, _ bool) string {
	return fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
}

func (clickhouseDialect) CheckOptions() sqlcheck.Options { return sqlcheck.Options{Backticks: true} }

func (clickhouseDialect) Placeholder(int) string { return "?" }

func (clickhouseDialect) LockSuffix() string { return "" }

// ClickHouse has no transactions that isolate anything; reads need no
// read-only transaction and the server setting "readonly" does the refusing.
func (clickhouseDialect) noReadOnlyTx() {}

func (clickhouseDialect) ColumnTypes() []string {
	return []string{"int8", "int16", "int32", "int64", "uint8", "uint16", "uint32", "uint64", "float32", "float64", "decimal",
		"string", "fixedstring", "date", "date32", "datetime", "datetime64", "uuid", "bool", "json", "ipv4", "ipv6"}
}

func (clickhouseDialect) typeAliases() map[string]string {
	return map[string]string{"int": "int32", "integer": "int32", "bigint": "int64", "text": "string", "varchar": "string", "double": "float64", "float": "float32"}
}

func (clickhouseDialect) DefaultExpressions() []string {
	return []string{"now()", "today()", "generateUUIDv4()", "NULL"}
}

func (d clickhouseDialect) ColumnDDL(column ColumnSpec, _ bool) (string, bool, error) {
	if column.AutoIncrement {
		return "", false, fmt.Errorf("%w: ClickHouse has no auto increment", ErrBadSpec)
	}
	typeName := chTypeName(column.Type)
	if !column.NotNull && !column.PK {
		typeName = "Nullable(" + typeName + ")"
	}
	line := d.QuoteIdent(column.Name) + " " + typeName
	if column.Default != "" {
		line += " DEFAULT " + column.Default
	}
	return line, true, nil // the key goes into ORDER BY, see createSuffix
}

// chTypeName restores the case ClickHouse needs (Int32, String, DateTime64).
func chTypeName(spec string) string {
	base, rest, _ := strings.Cut(spec, "(")
	names := map[string]string{"int8": "Int8", "int16": "Int16", "int32": "Int32", "int64": "Int64", "uint8": "UInt8", "uint16": "UInt16",
		"uint32": "UInt32", "uint64": "UInt64", "float32": "Float32", "float64": "Float64", "decimal": "Decimal", "string": "String",
		"fixedstring": "FixedString", "date": "Date", "date32": "Date32", "datetime": "DateTime", "datetime64": "DateTime64",
		"uuid": "UUID", "bool": "Bool", "json": "JSON", "ipv4": "IPv4", "ipv6": "IPv6"}
	if name, ok := names[base]; ok {
		base = name
	}
	if rest != "" {
		return base + "(" + rest
	}
	return base
}

// createSuffix completes CREATE TABLE: every ClickHouse table needs an
// engine and a sorting key.
func (d clickhouseDialect) createSuffix(spec TableSpec) string {
	var key []string
	for _, column := range spec.Columns {
		if column.PK {
			key = append(key, d.QuoteIdent(column.Name))
		}
	}
	order := "tuple()"
	if len(key) > 0 {
		order = "(" + strings.Join(key, ", ") + ")"
	}
	return "\nENGINE = MergeTree\nORDER BY " + order
}

const clickhouseSystemSchemas = `('system', 'INFORMATION_SCHEMA', 'information_schema')`

func (clickhouseDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM system.databases WHERE name NOT IN `+clickhouseSystemSchemas+` ORDER BY name`)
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
	sort.Strings(schemas)
	return schemas, rows.Err()
}

func (d clickhouseDialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	rows, err := q.QueryContext(ctx, `SELECT name, engine FROM system.tables WHERE database = ? AND NOT is_temporary ORDER BY name`, schema)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []Table
	for rows.Next() {
		var name, engine string
		if err := rows.Scan(&name, &engine); err != nil {
			return nil, fmt.Errorf("scan table: %w", err)
		}
		table := Table{Schema: schema, Name: name, Kind: "table"}
		switch engine {
		case "View", "LiveView", "WindowView":
			table.Kind, table.View = "view", true
		case "MaterializedView":
			table.Kind, table.View = "matview", true
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i].Name < tables[j].Name })
	if len(tables) == 0 {
		known, err := d.Schemas(ctx, q)
		if err != nil {
			return nil, err
		}
		if !contains(known, schema) {
			return nil, fmt.Errorf("%w: schema %q", ErrNotFound, schema)
		}
	}
	return tables, nil
}

func (clickhouseDialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	rows, err := q.QueryContext(ctx, `SELECT name, type, default_kind, default_expression FROM system.columns
		WHERE database = ? AND table = ? ORDER BY position`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []Column
	for rows.Next() {
		var column Column
		var kind, expression string
		if err := rows.Scan(&column.Name, &column.Type, &kind, &expression); err != nil {
			return nil, fmt.Errorf("scan column: %w", err)
		}
		column.Nullable = strings.HasPrefix(column.Type, "Nullable(")
		if expression != "" {
			def := expression
			column.Default = &def
		}
		if kind == "MATERIALIZED" || kind == "ALIAS" || kind == "EPHEMERAL" {
			column.Extra = kind
		}
		columns = append(columns, column) // no PK: a ClickHouse key does not identify rows
	}
	return columns, rows.Err()
}

func (clickhouseDialect) Indexes(ctx context.Context, q Querier, table Table) ([]Index, error) {
	var indexes []Index
	var sorting, primary string
	if err := q.QueryRowContext(ctx, `SELECT sorting_key, primary_key FROM system.tables WHERE database = ? AND name = ?`, table.Schema, table.Name).Scan(&sorting, &primary); err == nil {
		if primary != "" {
			indexes = append(indexes, Index{Name: "PRIMARY", Definition: "PRIMARY KEY (" + primary + ")"})
		}
		if sorting != "" && sorting != primary {
			indexes = append(indexes, Index{Name: "ORDER BY", Definition: "ORDER BY (" + sorting + ")"})
		}
	}
	rows, err := q.QueryContext(ctx, `SELECT name, expr, type_full FROM system.data_skipping_indices WHERE database = ? AND table = ? ORDER BY name`, table.Schema, table.Name)
	if err != nil {
		return indexes, nil
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, expression, kind string
		if err := rows.Scan(&name, &expression, &kind); err != nil {
			return nil, fmt.Errorf("scan index: %w", err)
		}
		indexes = append(indexes, Index{Name: name, Definition: "INDEX " + name + " " + expression + " TYPE " + kind})
	}
	return indexes, rows.Err()
}

func (clickhouseDialect) ForeignKeys(context.Context, Querier, Table) ([]ForeignKey, error) {
	return nil, nil
}

func (d clickhouseDialect) Definition(ctx context.Context, q Querier, info TableInfo) (string, error) {
	var statement string
	if err := q.QueryRowContext(ctx, `SELECT create_table_query FROM system.tables WHERE database = ? AND name = ?`, info.Table.Schema, info.Table.Name).Scan(&statement); err != nil {
		return "", fmt.Errorf("table definition: %w", err)
	}
	return statement, nil
}

// checkSyntax: the driver cannot prepare statements without running them, so
// mistakes surface when the statement runs.
func (clickhouseDialect) checkSyntax(context.Context, *sql.Conn, string) error { return nil }
