package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/go-sql-driver/mysql" // pure Go driver

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

// tunnelNets numbers the dialers registered with the MySQL driver, whose
// registry is global and keyed by name.
var tunnelNets atomic.Uint64

func openMySQL(uri string, opts Options, maria bool) (*sql.DB, error) {
	config, err := mysqlParse(uri, opts.ReadOnly, maria)
	if err != nil {
		return nil, err
	}
	if opts.Dial != nil {
		name := fmt.Sprintf("datahelmsman-tunnel-%d", tunnelNets.Add(1))
		mysql.RegisterDialContext(name, func(ctx context.Context, addr string) (net.Conn, error) {
			return opts.Dial(ctx, "tcp", addr)
		})
		config.Net = name
	}
	connector, err := mysql.NewConnector(config)
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	return sql.OpenDB(connector), nil
}

// mysqlDialect serves MySQL and MariaDB. A MySQL "database" is what other
// engines call a schema, so the explorer lists databases as schemas.
type mysqlDialect struct{ maria bool }

func (d mysqlDialect) Kind() string {
	if d.maria {
		return "mariadb"
	}
	return "mysql"
}

func (mysqlDialect) QuoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func (d mysqlDialect) QuoteTable(schema, table string) string {
	return d.QuoteIdent(schema) + "." + d.QuoteIdent(table)
}

func (mysqlDialect) Page(limit, offset int, _ bool) string {
	return fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
}

func (mysqlDialect) CheckOptions() sqlcheck.Options { return sqlcheck.Options{Backticks: true} }

func (mysqlDialect) Placeholder(int) string { return "?" }

func (mysqlDialect) LockSuffix() string { return " FOR UPDATE" }

func (mysqlDialect) ColumnTypes() []string {
	return []string{"tinyint", "smallint", "mediumint", "int", "integer", "bigint", "decimal", "numeric", "float", "double",
		"boolean", "char", "varchar", "tinytext", "text", "mediumtext", "longtext", "date", "time", "datetime", "timestamp",
		"year", "json", "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob"}
}

func (mysqlDialect) DefaultExpressions() []string {
	return []string{"CURRENT_TIMESTAMP", "NOW()", "CURRENT_DATE", "TRUE", "FALSE", "NULL"}
}

func (d mysqlDialect) ColumnDDL(column ColumnSpec, soleKey bool) (string, bool, error) {
	line := d.QuoteIdent(column.Name) + " " + column.Type
	if column.NotNull || column.PK {
		line += " NOT NULL"
	}
	inline := false
	switch {
	case column.AutoIncrement:
		switch strings.SplitN(column.Type, "(", 2)[0] {
		case "tinyint", "smallint", "mediumint", "int", "integer", "bigint":
		default:
			return "", false, fmt.Errorf("%w: auto increment needs an integer column", ErrBadSpec)
		}
		if !column.PK || !soleKey {
			return "", false, fmt.Errorf("%w: auto increment needs to be the primary key", ErrBadSpec)
		}
		line += " AUTO_INCREMENT PRIMARY KEY"
		inline = true
	case column.Default != "":
		line += " DEFAULT " + column.Default
	}
	return line, inline, nil
}

// systemSchemas are hidden from the explorer.
const mysqlSystemSchemas = `('information_schema', 'mysql', 'performance_schema', 'sys')`

func (mysqlDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT schema_name FROM information_schema.schemata
		WHERE schema_name NOT IN `+mysqlSystemSchemas+` ORDER BY schema_name`)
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

func (d mysqlDialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	rows, err := q.QueryContext(ctx, `SELECT table_name, table_type FROM information_schema.tables
		WHERE table_schema = ? AND table_type IN ('BASE TABLE', 'VIEW', 'SYSTEM VERSIONED') ORDER BY table_name`, schema)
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
		table := Table{Schema: schema, Name: name, Kind: "table"}
		if kind == "VIEW" {
			table.Kind, table.View = "view", true
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The server sorts with the collation of its catalog, which differs
	// between MySQL and MariaDB.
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

func (d mysqlDialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	keyed := map[string]int{}
	keys, err := q.QueryContext(ctx, `SELECT column_name, ordinal_position FROM information_schema.key_column_usage
		WHERE table_schema = ? AND table_name = ? AND constraint_name = 'PRIMARY'`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("primary key: %w", err)
	}
	for keys.Next() {
		var (
			name     string
			position int
		)
		if err := keys.Scan(&name, &position); err != nil {
			_ = keys.Close()
			return nil, fmt.Errorf("scan key: %w", err)
		}
		keyed[name] = position
	}
	err = keys.Err()
	_ = keys.Close()
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT column_name, column_type, is_nullable = 'YES', column_default, extra
		FROM information_schema.columns WHERE table_schema = ? AND table_name = ? ORDER BY ordinal_position`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []Column
	for rows.Next() {
		var (
			column Column
			dflt   sql.NullString
		)
		if err := rows.Scan(&column.Name, &column.Type, &column.Nullable, &dflt, &column.Extra); err != nil {
			return nil, fmt.Errorf("scan column: %w", err)
		}
		// MariaDB reports "NULL" for a nullable column without default.
		if dflt.Valid && (!d.maria || dflt.String != "NULL") {
			value := dflt.String
			column.Default = &value
		}
		column.Extra = strings.TrimSpace(strings.ReplaceAll(column.Extra, "DEFAULT_GENERATED", ""))
		column.PK = keyed[column.Name]
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func (d mysqlDialect) Indexes(ctx context.Context, q Querier, table Table) ([]Index, error) {
	rows, err := q.QueryContext(ctx, `SELECT index_name, non_unique, column_name, sub_part, index_type
		FROM information_schema.statistics WHERE table_schema = ? AND table_name = ?
		ORDER BY index_name, seq_in_index`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("indexes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var indexes []Index
	var parts []string
	var kind string
	flush := func() {
		if len(indexes) == 0 {
			return
		}
		last := &indexes[len(indexes)-1]
		last.Definition = fmt.Sprintf("%s (%s) USING %s", indexKeyword(*last), strings.Join(parts, ", "), kind)
	}
	for rows.Next() {
		var (
			name, indexType string
			nonUnique       int
			column          sql.NullString
			sub             sql.NullInt64
		)
		if err := rows.Scan(&name, &nonUnique, &column, &sub, &indexType); err != nil {
			return nil, fmt.Errorf("scan index: %w", err)
		}
		if len(indexes) == 0 || indexes[len(indexes)-1].Name != name {
			flush()
			indexes = append(indexes, Index{Name: name, Unique: nonUnique == 0})
			parts, kind = nil, indexType
		}
		part := "(expression)"
		if column.Valid {
			part = d.QuoteIdent(column.String)
			if sub.Valid {
				part += "(" + strconv.FormatInt(sub.Int64, 10) + ")"
			}
		}
		parts = append(parts, part)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	flush()
	return indexes, nil
}

func indexKeyword(index Index) string {
	switch {
	case index.Name == "PRIMARY":
		return "PRIMARY KEY"
	case index.Unique:
		return "UNIQUE KEY " + mysqlDialect{}.QuoteIdent(index.Name)
	}
	return "KEY " + mysqlDialect{}.QuoteIdent(index.Name)
}

func (d mysqlDialect) ForeignKeys(ctx context.Context, q Querier, table Table) ([]ForeignKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.constraint_name, k.column_name, k.referenced_table_schema, k.referenced_table_name,
			k.referenced_column_name, r.update_rule, r.delete_rule
		FROM information_schema.key_column_usage k
		JOIN information_schema.referential_constraints r ON r.constraint_schema = k.constraint_schema
			AND r.constraint_name = k.constraint_name AND r.table_name = k.table_name
		WHERE k.table_schema = ? AND k.table_name = ? AND k.referenced_table_name IS NOT NULL
		ORDER BY k.constraint_name, k.ordinal_position`, table.Schema, table.Name)
	if err != nil {
		return nil, fmt.Errorf("foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type foreign struct {
		name, schema, table, update, delete string
		columns, referenced                 []string
		rawColumns, rawReferenced           []string
	}
	var found []*foreign
	for rows.Next() {
		var name, column, schema, target, referenced, update, deleteRule string
		if err := rows.Scan(&name, &column, &schema, &target, &referenced, &update, &deleteRule); err != nil {
			return nil, fmt.Errorf("scan foreign key: %w", err)
		}
		if len(found) == 0 || found[len(found)-1].name != name {
			found = append(found, &foreign{name: name, schema: schema, table: target, update: update, delete: deleteRule})
		}
		last := found[len(found)-1]
		last.columns = append(last.columns, d.QuoteIdent(column))
		last.referenced = append(last.referenced, d.QuoteIdent(referenced))
		last.rawColumns = append(last.rawColumns, column)
		last.rawReferenced = append(last.rawReferenced, referenced)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	keys := make([]ForeignKey, len(found))
	for index, f := range found {
		keys[index] = ForeignKey{Name: f.name, Definition: fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s (%s) ON UPDATE %s ON DELETE %s",
			strings.Join(f.columns, ", "), d.QuoteTable(f.schema, f.table), strings.Join(f.referenced, ", "), f.update, f.delete),
			Columns: f.rawColumns, RefSchema: f.schema, RefTable: f.table, RefColumns: f.rawReferenced}
	}
	return keys, nil
}

// Definition uses the server's own SHOW CREATE TABLE; views are rebuilt from
// their stored select because SHOW CREATE VIEW embeds the definer.
func (d mysqlDialect) Definition(ctx context.Context, q Querier, info TableInfo) (string, error) {
	if info.Table.View {
		return d.viewDDL(ctx, q, info.Table)
	}
	var name, ddl string
	if err := q.QueryRowContext(ctx, "SHOW CREATE TABLE "+d.QuoteTable(info.Table.Schema, info.Table.Name)).Scan(&name, &ddl); err != nil {
		return "", fmt.Errorf("show create table: %w", err)
	}
	return ddl + ";\n", nil
}

// viewDDL returns CREATE VIEW without the schema qualifiers MySQL stores in
// the definition, so the statement also works in a database of another name.
func (d mysqlDialect) viewDDL(ctx context.Context, q Querier, table Table) (string, error) {
	var definition string
	if err := q.QueryRowContext(ctx, `SELECT view_definition FROM information_schema.views WHERE table_schema = ? AND table_name = ?`,
		table.Schema, table.Name).Scan(&definition); err != nil {
		return "", fmt.Errorf("view definition: %w", err)
	}
	definition = strings.ReplaceAll(definition, d.QuoteIdent(table.Schema)+".", "")
	return fmt.Sprintf("CREATE VIEW %s AS\n%s;\n", d.QuoteIdent(table.Name), definition), nil
}

func (d mysqlDialect) databases(ctx context.Context, q Querier) ([]DatabaseInfo, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.schema_name, COALESCE(SUM(t.data_length + t.index_length), 0),
			COALESCE(s.schema_name = DATABASE(), 0)
		FROM information_schema.schemata s LEFT JOIN information_schema.tables t ON t.table_schema = s.schema_name
		WHERE s.schema_name NOT IN `+mysqlSystemSchemas+` GROUP BY s.schema_name ORDER BY s.schema_name`)
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list []DatabaseInfo
	for rows.Next() {
		var info DatabaseInfo
		if err := rows.Scan(&info.Name, &info.Size, &info.Current); err != nil {
			return nil, fmt.Errorf("scan database: %w", err)
		}
		list = append(list, info)
	}
	return list, rows.Err()
}

func (d mysqlDialect) createDatabase(name string) string {
	return "CREATE DATABASE " + d.QuoteIdent(name) + " CHARACTER SET utf8mb4"
}

func (d mysqlDialect) dropDatabase(name string) string { return "DROP DATABASE " + d.QuoteIdent(name) }

// emptyInsert is MySQL's spelling of INSERT ... DEFAULT VALUES.
func (d mysqlDialect) emptyInsert(table string) string {
	return "INSERT INTO " + table + " () VALUES ()"
}

// keyArg sends integer keys as numbers. Compared with a string, MySQL
// converts both sides to floating point, which cannot tell apart BIGINT
// values above 2^53 and could address the wrong row.
func (mysqlDialect) keyArg(column Column, value string) any {
	lower := strings.ToLower(column.Type)
	base := strings.SplitN(lower, "(", 2)[0]
	base = strings.Fields(base + " ")[0]
	switch base {
	case "tinyint", "smallint", "mediumint", "int", "integer", "bigint":
		if strings.Contains(lower, "unsigned") {
			if number, err := strconv.ParseUint(value, 10, 64); err == nil {
				return number
			}
		} else if number, err := strconv.ParseInt(value, 10, 64); err == nil {
			return number
		}
	}
	return value
}

// skipSyntaxError reports server errors that only say a statement cannot be
// prepared (error 1295), not that it is wrong.
func (mysqlDialect) skipSyntaxError(err error) bool {
	var failure *mysql.MySQLError
	return errors.As(err, &failure) && failure.Number == 1295
}
