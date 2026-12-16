package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	mssql "github.com/microsoft/go-mssqldb" // pure Go driver

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

func openMSSQL(uri string, opts Options) (*sql.DB, error) {
	dsn, err := mssqlParse(uri)
	if err != nil {
		return nil, err
	}
	connector, err := mssql.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlserver: %w", err)
	}
	if opts.Dial != nil {
		connector.Dialer = dialerFunc(opts.Dial)
	}
	return sql.OpenDB(connector), nil
}

// mssqlDialect serves Microsoft SQL Server.
type mssqlDialect struct{}

func (mssqlDialect) Kind() string { return "mssql" }

func (mssqlDialect) QuoteIdent(name string) string {
	return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
}

func (d mssqlDialect) QuoteTable(schema, table string) string {
	return d.QuoteIdent(schema) + "." + d.QuoteIdent(table)
}

// Page needs an ORDER BY; without one the order is left to the server.
func (mssqlDialect) Page(limit, offset int, ordered bool) string {
	prefix := ""
	if !ordered {
		prefix = " ORDER BY (SELECT NULL)"
	}
	return fmt.Sprintf("%s OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", prefix, offset, limit)
}

func (mssqlDialect) CheckOptions() sqlcheck.Options { return sqlcheck.Options{Brackets: true} }

func (mssqlDialect) Placeholder(n int) string { return fmt.Sprintf("@p%d", n) }

// LockSuffix is unused: SQL Server locks with a table hint (see lockedSelect).
func (mssqlDialect) LockSuffix() string { return "" }

func (mssqlDialect) lockedSelect(list, table, condition string) string {
	return "SELECT " + list + " FROM " + table + " WITH (UPDLOCK, ROWLOCK, HOLDLOCK) WHERE " + condition
}

// noReadOnlyTx marks that SQL Server has no read-only transactions.
func (mssqlDialect) noReadOnlyTx() {}

// typeAliases lets users type the names other engines use.
func (mssqlDialect) typeAliases() map[string]string {
	return map[string]string{"integer": "int", "boolean": "bit", "bool": "bit", "double": "float", "double precision": "float"}
}

func (mssqlDialect) stringLiteralPrefix() string { return "N" }

func (mssqlDialect) ColumnTypes() []string {
	return []string{"tinyint", "smallint", "int", "bigint", "decimal", "numeric", "money", "smallmoney", "float", "real", "bit",
		"char", "varchar", "nchar", "nvarchar", "date", "time", "datetime", "datetime2", "smalldatetime", "datetimeoffset",
		"uniqueidentifier", "binary", "varbinary", "xml"}
}

func (mssqlDialect) DefaultExpressions() []string {
	return []string{"GETDATE()", "GETUTCDATE()", "SYSDATETIME()", "SYSUTCDATETIME()", "CURRENT_TIMESTAMP", "NEWID()", "NULL"}
}

func (d mssqlDialect) ColumnDDL(column ColumnSpec, _ bool) (string, bool, error) {
	line := d.QuoteIdent(column.Name) + " " + column.Type
	switch {
	case column.AutoIncrement:
		switch strings.SplitN(column.Type, "(", 2)[0] {
		case "tinyint", "smallint", "int", "bigint", "decimal", "numeric":
			line += " IDENTITY(1,1)"
		default:
			return "", false, fmt.Errorf("%w: auto increment needs an integer column", ErrBadSpec)
		}
	case column.Default != "":
		line += " DEFAULT " + column.Default
	}
	if column.NotNull || column.PK {
		line += " NOT NULL"
	} else {
		line += " NULL"
	}
	return line, false, nil
}

var mssqlHiddenSchemas = `('sys', 'INFORMATION_SCHEMA', 'guest', 'db_accessadmin', 'db_backupoperator', 'db_datareader', 'db_datawriter',
	'db_ddladmin', 'db_denydatareader', 'db_denydatawriter', 'db_owner', 'db_securityadmin')`

func (mssqlDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM sys.schemas WHERE name NOT IN `+mssqlHiddenSchemas)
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

func (d mssqlDialect) Tables(ctx context.Context, q Querier, schema string) ([]Table, error) {
	rows, err := q.QueryContext(ctx, `SELECT o.name, o.type FROM sys.objects o JOIN sys.schemas s ON s.schema_id = o.schema_id
		WHERE s.name = @p1 AND o.type IN ('U', 'V') AND o.is_ms_shipped = 0`, schema)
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
		if strings.TrimSpace(kind) == "V" {
			table.Kind, table.View = "view", true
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

// object is the OBJECT_ID argument for a table: names are catalog-checked and
// quoted, so no user text reaches the query unescaped.
func (d mssqlDialect) object(table Table) string { return d.QuoteTable(table.Schema, table.Name) }

func (d mssqlDialect) Columns(ctx context.Context, q Querier, table Table) ([]Column, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.name,
			CASE WHEN t.name IN ('varchar', 'char', 'varbinary', 'binary')
				THEN t.name + '(' + CASE WHEN c.max_length = -1 THEN 'max' ELSE CAST(c.max_length AS varchar(10)) END + ')'
			WHEN t.name IN ('nvarchar', 'nchar')
				THEN t.name + '(' + CASE WHEN c.max_length = -1 THEN 'max' ELSE CAST(c.max_length / 2 AS varchar(10)) END + ')'
			WHEN t.name IN ('decimal', 'numeric') THEN t.name + '(' + CAST(c.precision AS varchar(10)) + ',' + CAST(c.scale AS varchar(10)) + ')'
			WHEN t.name IN ('datetime2', 'datetimeoffset', 'time') THEN t.name + '(' + CAST(c.scale AS varchar(10)) + ')'
			ELSE t.name END,
			c.is_nullable, dc.definition, ISNULL(pk.key_ordinal, 0),
			CASE WHEN c.is_identity = 1 THEN 'IDENTITY(' + CAST(idc.seed_value AS varchar(40)) + ',' + CAST(idc.increment_value AS varchar(40)) + ')'
				WHEN c.is_computed = 1 THEN 'AS ' + cc.definition + CASE WHEN cc.is_persisted = 1 THEN ' PERSISTED' ELSE '' END
				ELSE '' END
		FROM sys.columns c
		JOIN sys.types t ON t.user_type_id = CASE WHEN c.system_type_id = 240 THEN c.user_type_id ELSE c.system_type_id END
		LEFT JOIN sys.default_constraints dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
		LEFT JOIN sys.identity_columns idc ON idc.object_id = c.object_id AND idc.column_id = c.column_id
		LEFT JOIN sys.computed_columns cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
		LEFT JOIN (SELECT ic.object_id, ic.column_id, ic.key_ordinal FROM sys.index_columns ic
			JOIN sys.indexes i ON i.object_id = ic.object_id AND i.index_id = ic.index_id WHERE i.is_primary_key = 1) pk
			ON pk.object_id = c.object_id AND pk.column_id = c.column_id
		WHERE c.object_id = OBJECT_ID(@p1) ORDER BY c.column_id`, d.object(table))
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
		if err := rows.Scan(&column.Name, &column.Type, &column.Nullable, &dflt, &column.PK, &column.Extra); err != nil {
			return nil, fmt.Errorf("scan column: %w", err)
		}
		if dflt.Valid {
			value := dflt.String
			column.Default = &value
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

type mssqlIndex struct {
	name, kind, filter, keys, included string
	unique, primary, constraint        bool
}

func (d mssqlDialect) indexes(ctx context.Context, q Querier, table Table) ([]mssqlIndex, error) {
	rows, err := q.QueryContext(ctx, `SELECT i.name, i.type_desc, i.is_unique, i.is_primary_key, i.is_unique_constraint, ISNULL(i.filter_definition, ''),
			ISNULL((SELECT STRING_AGG(CAST(QUOTENAME(c.name) + CASE WHEN ic.is_descending_key = 1 THEN ' DESC' ELSE '' END AS nvarchar(max)), ', ')
				WITHIN GROUP (ORDER BY ic.key_ordinal) FROM sys.index_columns ic JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
				WHERE ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.is_included_column = 0), ''),
			ISNULL((SELECT STRING_AGG(CAST(QUOTENAME(c.name) AS nvarchar(max)), ', ') WITHIN GROUP (ORDER BY c.column_id)
				FROM sys.index_columns ic JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
				WHERE ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.is_included_column = 1), '')
		FROM sys.indexes i WHERE i.object_id = OBJECT_ID(@p1) AND i.type > 0 AND i.is_hypothetical = 0 ORDER BY i.name`, d.object(table))
	if err != nil {
		return nil, fmt.Errorf("indexes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list []mssqlIndex
	for rows.Next() {
		var index mssqlIndex
		if err := rows.Scan(&index.name, &index.kind, &index.unique, &index.primary, &index.constraint, &index.filter, &index.keys, &index.included); err != nil {
			return nil, fmt.Errorf("scan index: %w", err)
		}
		list = append(list, index)
	}
	return list, rows.Err()
}

func (d mssqlDialect) Indexes(ctx context.Context, q Querier, table Table) ([]Index, error) {
	list, err := d.indexes(ctx, q, table)
	if err != nil {
		return nil, err
	}
	indexes := make([]Index, len(list))
	for index, item := range list {
		definition := item.kind + " (" + item.keys + ")"
		if item.primary {
			definition = "PRIMARY KEY " + definition
		} else if item.constraint {
			definition = "UNIQUE " + definition
		}
		if item.included != "" {
			definition += " INCLUDE (" + item.included + ")"
		}
		if item.filter != "" {
			definition += " WHERE " + item.filter
		}
		indexes[index] = Index{Name: item.name, Unique: item.unique, Definition: definition}
	}
	return indexes, nil
}

type mssqlForeignKey struct {
	name, schema, table, onDelete, onUpdate, columns, referenced string
	// rawColumns and rawReferenced hold the plain names, separated by CHAR(31).
	rawColumns, rawReferenced string
}

func (d mssqlDialect) foreignKeys(ctx context.Context, q Querier, table Table) ([]mssqlForeignKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT fk.name, rs.name, rt.name, fk.delete_referential_action_desc, fk.update_referential_action_desc,
			STRING_AGG(CAST(QUOTENAME(pc.name) AS nvarchar(max)), ', ') WITHIN GROUP (ORDER BY fkc.constraint_column_id),
			STRING_AGG(CAST(QUOTENAME(rc.name) AS nvarchar(max)), ', ') WITHIN GROUP (ORDER BY fkc.constraint_column_id),
			STRING_AGG(CAST(pc.name AS nvarchar(max)), CHAR(31)) WITHIN GROUP (ORDER BY fkc.constraint_column_id),
			STRING_AGG(CAST(rc.name AS nvarchar(max)), CHAR(31)) WITHIN GROUP (ORDER BY fkc.constraint_column_id)
		FROM sys.foreign_keys fk
		JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
		JOIN sys.columns pc ON pc.object_id = fkc.parent_object_id AND pc.column_id = fkc.parent_column_id
		JOIN sys.columns rc ON rc.object_id = fkc.referenced_object_id AND rc.column_id = fkc.referenced_column_id
		JOIN sys.tables rt ON rt.object_id = fk.referenced_object_id JOIN sys.schemas rs ON rs.schema_id = rt.schema_id
		WHERE fk.parent_object_id = OBJECT_ID(@p1)
		GROUP BY fk.name, rs.name, rt.name, fk.delete_referential_action_desc, fk.update_referential_action_desc ORDER BY fk.name`, d.object(table))
	if err != nil {
		return nil, fmt.Errorf("foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list []mssqlForeignKey
	for rows.Next() {
		var key mssqlForeignKey
		if err := rows.Scan(&key.name, &key.schema, &key.table, &key.onDelete, &key.onUpdate, &key.columns, &key.referenced, &key.rawColumns, &key.rawReferenced); err != nil {
			return nil, fmt.Errorf("scan foreign key: %w", err)
		}
		list = append(list, key)
	}
	return list, rows.Err()
}

func (d mssqlDialect) fkClause(key mssqlForeignKey) string {
	return fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s ON UPDATE %s", key.columns, d.QuoteTable(key.schema, key.table),
		key.referenced, strings.ReplaceAll(key.onDelete, "_", " "), strings.ReplaceAll(key.onUpdate, "_", " "))
}

func (d mssqlDialect) ForeignKeys(ctx context.Context, q Querier, table Table) ([]ForeignKey, error) {
	list, err := d.foreignKeys(ctx, q, table)
	if err != nil {
		return nil, err
	}
	keys := make([]ForeignKey, len(list))
	for index, key := range list {
		keys[index] = ForeignKey{
			Name: key.name, Definition: d.fkClause(key), Columns: strings.Split(key.rawColumns, "\x1f"),
			RefSchema: key.schema, RefTable: key.table, RefColumns: strings.Split(key.rawReferenced, "\x1f"),
		}
	}
	return keys, nil
}

// Definition rebuilds the DDL from the catalogs; SQL Server has no SHOW
// CREATE TABLE. Views come back as they were written.
func (d mssqlDialect) Definition(ctx context.Context, q Querier, info TableInfo) (string, error) {
	if info.Table.View {
		text, err := d.viewText(ctx, q, info.Table)
		return text + "\n", err
	}
	out, err := d.tableDDL(ctx, q, info)
	if err != nil {
		return "", err
	}
	indexes, err := d.indexDDL(ctx, q, info.Table)
	if err != nil {
		return "", err
	}
	for _, statement := range indexes {
		out += statement + ";\n"
	}
	keys, err := d.foreignKeys(ctx, q, info.Table)
	if err != nil {
		return "", err
	}
	for _, key := range keys {
		out += d.fkStatement(info.Table, key) + ";\n"
	}
	return out, nil
}

func (d mssqlDialect) fkStatement(table Table, key mssqlForeignKey) string {
	return fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s %s", d.QuoteTable(table.Schema, table.Name), d.QuoteIdent(key.name), d.fkClause(key))
}

func (d mssqlDialect) viewText(ctx context.Context, q Querier, table Table) (string, error) {
	var text sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT OBJECT_DEFINITION(OBJECT_ID(@p1))`, d.object(table)).Scan(&text); err != nil {
		return "", fmt.Errorf("view definition: %w", err)
	}
	if !text.Valid {
		return "", fmt.Errorf("view %s: the definition is not visible to this user or is encrypted", table.Name)
	}
	return strings.TrimSpace(text.String), nil
}

// tableDDL renders CREATE TABLE with primary key, unique and check
// constraints. Foreign keys and plain indexes are separate statements.
func (d mssqlDialect) tableDDL(ctx context.Context, q Querier, info TableInfo) (string, error) {
	table := info.Table
	lines := make([]string, 0, len(info.Columns)+2)
	for _, column := range info.Columns {
		line := "    " + d.QuoteIdent(column.Name)
		if strings.HasPrefix(column.Extra, "AS ") {
			lines = append(lines, line+" "+column.Extra)
			continue
		}
		line += " " + column.Type
		if strings.HasPrefix(column.Extra, "IDENTITY") {
			line += " " + column.Extra
		}
		if column.Default != nil {
			line += " DEFAULT " + *column.Default
		}
		if column.Nullable {
			line += " NULL"
		} else {
			line += " NOT NULL"
		}
		lines = append(lines, line)
	}
	rows, err := q.QueryContext(ctx, `SELECT kc.name, kc.type, i.type_desc,
			STRING_AGG(CAST(QUOTENAME(c.name) + CASE WHEN ic.is_descending_key = 1 THEN ' DESC' ELSE '' END AS nvarchar(max)), ', ') WITHIN GROUP (ORDER BY ic.key_ordinal)
		FROM sys.key_constraints kc JOIN sys.indexes i ON i.object_id = kc.parent_object_id AND i.index_id = kc.unique_index_id
		JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.is_included_column = 0
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE kc.parent_object_id = OBJECT_ID(@p1) GROUP BY kc.name, kc.type, i.type_desc ORDER BY kc.type, kc.name`, d.object(table))
	if err != nil {
		return "", fmt.Errorf("constraints: %w", err)
	}
	for rows.Next() {
		var name, kind, desc, columns string
		if err := rows.Scan(&name, &kind, &desc, &columns); err != nil {
			_ = rows.Close()
			return "", fmt.Errorf("scan constraint: %w", err)
		}
		keyword := "UNIQUE"
		if strings.TrimSpace(kind) == "PK" {
			keyword = "PRIMARY KEY"
		}
		lines = append(lines, fmt.Sprintf("    CONSTRAINT %s %s %s (%s)", d.QuoteIdent(name), keyword, desc, columns))
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return "", err
	}
	checks, err := q.QueryContext(ctx, `SELECT name, definition FROM sys.check_constraints WHERE parent_object_id = OBJECT_ID(@p1) ORDER BY name`, d.object(table))
	if err != nil {
		return "", fmt.Errorf("checks: %w", err)
	}
	defer func() { _ = checks.Close() }()
	for checks.Next() {
		var name, definition string
		if err := checks.Scan(&name, &definition); err != nil {
			return "", fmt.Errorf("scan check: %w", err)
		}
		lines = append(lines, fmt.Sprintf("    CONSTRAINT %s CHECK %s", d.QuoteIdent(name), definition))
	}
	if err := checks.Err(); err != nil {
		return "", err
	}
	return fmt.Sprintf("CREATE TABLE %s (\n%s\n);\n", d.QuoteTable(table.Schema, table.Name), strings.Join(lines, ",\n")), nil
}

// indexDDL returns CREATE INDEX for rowstore indexes that are not backed by
// a constraint.
func (d mssqlDialect) indexDDL(ctx context.Context, q Querier, table Table) ([]string, error) {
	list, err := d.indexes(ctx, q, table)
	if err != nil {
		return nil, err
	}
	var statements []string
	for _, item := range list {
		if item.primary || item.constraint || (item.kind != "CLUSTERED" && item.kind != "NONCLUSTERED") {
			continue
		}
		unique := ""
		if item.unique {
			unique = "UNIQUE "
		}
		statement := fmt.Sprintf("CREATE %s%s INDEX %s ON %s (%s)", unique, item.kind, d.QuoteIdent(item.name), d.QuoteTable(table.Schema, table.Name), item.keys)
		if item.included != "" {
			statement += " INCLUDE (" + item.included + ")"
		}
		if item.filter != "" {
			statement += " WHERE " + item.filter
		}
		statements = append(statements, statement)
	}
	return statements, nil
}

// selectList converts the types the driver would hand over as raw bytes or
// as time values without a usable text form.
func (d mssqlDialect) selectList(info TableInfo) string {
	parts := make([]string, len(info.Columns))
	for index, column := range info.Columns {
		name := d.QuoteIdent(column.Name)
		parts[index] = name
		expr := ""
		switch mssqlBase(column.Type) {
		case "uniqueidentifier":
			expr = "CONVERT(varchar(36), " + name + ")"
		case "date", "datetime", "datetime2", "smalldatetime":
			expr = "CONVERT(varchar(40), " + name + ", 126)"
		case "time", "datetimeoffset":
			expr = "CONVERT(varchar(40), " + name + ", 121)"
		case "hierarchyid":
			expr = "CAST(" + name + " AS nvarchar(4000))"
		case "geometry", "geography":
			expr = name + ".STAsText()"
		}
		if expr != "" {
			parts[index] = expr + " AS " + name
		}
	}
	return strings.Join(parts, ", ")
}

func mssqlBase(columnType string) string {
	return strings.ToLower(strings.SplitN(columnType, "(", 2)[0])
}

func (d mssqlDialect) databases(ctx context.Context, q Querier) ([]DatabaseInfo, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.name, ISNULL(SUSER_SNAME(d.owner_sid), ''),
			ISNULL((SELECT SUM(CAST(f.size AS bigint)) * 8192 FROM sys.master_files f WHERE f.database_id = d.database_id), -1),
			CASE WHEN d.name = DB_NAME() THEN 1 ELSE 0 END
		FROM sys.databases d WHERE d.database_id > 4 AND d.state = 0 ORDER BY d.name`)
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list []DatabaseInfo
	for rows.Next() {
		var info DatabaseInfo
		if err := rows.Scan(&info.Name, &info.Owner, &info.Size, &info.Current); err != nil {
			return nil, fmt.Errorf("scan database: %w", err)
		}
		list = append(list, info)
	}
	return list, rows.Err()
}

func (d mssqlDialect) createDatabase(name string) string {
	return "CREATE DATABASE " + d.QuoteIdent(name)
}

func (d mssqlDialect) dropDatabase(name string) string { return "DROP DATABASE " + d.QuoteIdent(name) }

// checkSyntax compiles a statement without running it. The driver prepares
// lazily, so it asks the server to describe the result instead; that parses
// the text and resolves the names. Errors that only mean the description is
// impossible (undeclared variables, temporary tables from earlier statements,
// metadata limits) are not mistakes in the statement.
func (mssqlDialect) checkSyntax(ctx context.Context, conn *sql.Conn, text string) error {
	rows, err := conn.QueryContext(ctx, "EXEC sp_describe_first_result_set @tsql = @p1", text)
	if err == nil {
		for rows.Next() {
		}
		err = rows.Err()
		_ = rows.Close()
	}
	var failure mssql.Error
	if errors.As(err, &failure) {
		// The server reports a chain of errors; only an all-harmless chain is ignored.
		all := failure.All
		if len(all) == 0 {
			all = []mssql.Error{failure}
		}
		harmless := true
		for _, one := range all {
			harmless = harmless && (one.Number == 137 || one.Number == 1087 || (one.Number >= 11500 && one.Number < 11600 && one.Number != 11501 && one.Number != 11529))
		}
		if harmless {
			return nil
		}
	}
	return err
}

// dialerFunc adapts a dial function to the driver's Dialer interface.
type dialerFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func (f dialerFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}
