package service

import (
	"context"
	"io"
	"slices"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// SQLSchemas lists the schemas of a SQL connection.
func (p *Pool) SQLSchemas(ctx context.Context, conn string) ([]string, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return nil, err
	}
	return db.Schemas(ctx)
}

// SQLTables lists the tables and views of one schema.
func (p *Pool) SQLTables(ctx context.Context, conn, schema string) ([]sqldb.Table, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return nil, err
	}
	return db.Tables(ctx, schema)
}

// SQLRead returns one page of a table or view.
func (p *Pool) SQLRead(ctx context.Context, conn, schema, table string, request sqldb.ReadRequest) (sqldb.Result, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.Result{}, err
	}
	return db.Read(ctx, schema, table, request)
}

// SQLDescribe returns the structure and DDL of a table or view.
func (p *Pool) SQLDescribe(ctx context.Context, conn, schema, table string) (sqldb.TableInfo, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.TableInfo{}, err
	}
	return db.Describe(ctx, schema, table)
}

// SQLColumns returns the columns of a table (no indexes or DDL).
func (p *Pool) SQLColumns(ctx context.Context, conn, schema, table string) (sqldb.TableInfo, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.TableInfo{}, err
	}
	return db.Columns(ctx, schema, table)
}

// SQLRow loads one record by primary key.
func (p *Pool) SQLRow(ctx context.Context, conn, schema, table string, key map[string]string) (sqldb.Row, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.Row{}, err
	}
	return db.Row(ctx, schema, table, key)
}

// SQLInsert adds a record.
func (p *Pool) SQLInsert(ctx context.Context, conn, schema, table string, values map[string]sqldb.FieldValue) error {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.Insert(ctx, schema, table, values)
}

// SQLUpdate changes a record if it still has the given revision.
func (p *Pool) SQLUpdate(ctx context.Context, conn, schema, table string, key map[string]string, revision string, values map[string]sqldb.FieldValue) error {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.Update(ctx, schema, table, key, revision, values)
}

// SQLApplyChanges runs a batch of updates and deletes in one transaction.
func (p *Pool) SQLApplyChanges(ctx context.Context, conn, schema, table string, changes []sqldb.RowChange) error {
	if slices.ContainsFunc(changes, func(c sqldb.RowChange) bool { return c.Delete }) {
		if err := p.mayDelete(conn); err != nil {
			return err
		}
	}
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.ApplyChanges(ctx, schema, table, changes)
}

// SQLDelete removes a record.
func (p *Pool) SQLDelete(ctx context.Context, conn, schema, table string, key map[string]string) error {
	if err := p.mayDelete(conn); err != nil {
		return err
	}
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.Delete(ctx, schema, table, key)
}

// SQLConsole runs or checks a SQL script.
func (p *Pool) SQLConsole(ctx context.Context, conn string, request sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) {
	request.ReadOnly = request.ReadOnly || p.readOnly(conn)
	request.NoDelete = request.NoDelete || p.noDeletes.Load()
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.ConsoleResult{}, err
	}
	return db.Console(ctx, request)
}

// SQLColumnTypes lists the column types the table editor offers.
func (p *Pool) SQLColumnTypes(ctx context.Context, conn string) ([]string, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return nil, err
	}
	return db.ColumnTypes(), nil
}

// SQLPreviewTable renders the CREATE TABLE statement without running it.
func (p *Pool) SQLPreviewTable(ctx context.Context, conn string, spec sqldb.TableSpec) (string, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return "", err
	}
	return db.BuildCreateTable(spec)
}

// SQLCreateTable creates a table and returns the statement that ran.
func (p *Pool) SQLCreateTable(ctx context.Context, conn string, spec sqldb.TableSpec) (string, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return "", err
	}
	return db.CreateTable(ctx, spec)
}

// SQLDropTable removes a table or view.
func (p *Pool) SQLDropTable(ctx context.Context, conn, schema, table string) error {
	if err := p.mayDelete(conn); err != nil {
		return err
	}
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.DropTable(ctx, schema, table)
}

// SQLDatabases lists the databases of a server.
func (p *Pool) SQLDatabases(ctx context.Context, conn string) ([]sqldb.DatabaseInfo, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return nil, err
	}
	return db.Databases(ctx)
}

// SQLCreateDatabase creates a database on the server.
func (p *Pool) SQLCreateDatabase(ctx context.Context, conn, name string) error {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.CreateDatabase(ctx, name)
}

// SQLDropDatabase drops a database on the server.
func (p *Pool) SQLDropDatabase(ctx context.Context, conn, name string) error {
	if err := p.mayDelete(conn); err != nil {
		return err
	}
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.DropDatabase(ctx, name)
}

// SQLDump streams a SQL script of the selected structure and data to w.
func (p *Pool) SQLDump(ctx context.Context, conn string, w io.Writer, request sqldb.DumpRequest) error {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.Dump(ctx, w, request)
}

// SQLExport streams the rows a table request selects in one export format.
func (p *Pool) SQLExport(ctx context.Context, conn, schema, table string, request sqldb.ReadRequest, format string, w io.Writer) error {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.Export(ctx, schema, table, request, format, w)
}

// SQLExportQuery streams the result of one read-only statement.
func (p *Pool) SQLExportQuery(ctx context.Context, conn, text, format string, w io.Writer) error {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return err
	}
	return db.ExportQuery(ctx, text, format, w)
}

// SQLReferencedBy lists the foreign keys that point at a table.
func (p *Pool) SQLReferencedBy(ctx context.Context, conn, schema, table string) ([]sqldb.Reference, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return nil, err
	}
	return db.ReferencedBy(ctx, schema, table)
}

// SQLSelect renders the SELECT that SQLRead would run for a request, with the
// filter values written into the text, for code snippets.
func (p *Pool) SQLSelect(ctx context.Context, conn, schema, table string, request sqldb.ReadRequest) (string, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return "", err
	}
	return db.SelectSQL(ctx, schema, table, request)
}

// SQLGraph returns the tables of a schema with their foreign keys.
func (p *Pool) SQLGraph(ctx context.Context, conn, schema string) (sqldb.SchemaGraph, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.SchemaGraph{}, err
	}
	return db.Graph(ctx, schema)
}

// SQLSearch finds tables and columns by name.
func (p *Pool) SQLSearch(ctx context.Context, conn, query string) (sqldb.SearchResult, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.SearchResult{}, err
	}
	return db.Search(ctx, query)
}

// SQLVocabulary returns table and column names for console completion.
func (p *Pool) SQLVocabulary(ctx context.Context, conn string) (sqldb.Vocabulary, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.Vocabulary{}, err
	}
	return db.Vocabulary(ctx)
}

// SQLImportCSV inserts the rows of a CSV file into a table.
func (p *Pool) SQLImportCSV(ctx context.Context, conn, schema, table string, input io.Reader, options sqldb.ImportOptions) (sqldb.ImportResult, error) {
	db, err := p.sqlDB(ctx, conn)
	if err != nil {
		return sqldb.ImportResult{}, err
	}
	return db.ImportCSV(ctx, schema, table, input, options)
}
