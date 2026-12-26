package web_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/cb"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/cql"
	"github.com/datahelmsman/datahelmsman/internal/kv"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

type fakeBackend struct {
	connections  []config.Connection
	ping         func(ctx context.Context, name string) error
	healthy      error
	databases    []string
	collections  []string
	documents    func(request service.DocumentsRequest) (service.DocumentsResult, error)
	err          error
	sqlTables    []sqldb.Table
	sqlRead      func(sqldb.ReadRequest) (sqldb.Result, error)
	sqlInfo      sqldb.TableInfo
	sqlRow       sqldb.Row
	console      func(sqldb.ConsoleRequest) (sqldb.ConsoleResult, error)
	sqlDatabases []sqldb.DatabaseInfo
	ddlErr       error // returned by table preview and creation only
	dump         func(io.Writer) error
	references   []sqldb.Reference
	entries      []storage.Entry
	graph        sqldb.SchemaGraph
	scripts      *scriptBook
	pipeline     func(stages []service.PipelineStage) (service.PipelineRun, error)

	document     func(id string) (bson.Raw, error)
	writes       *[]string // records "op:args" for write calls
	indexes      []service.IndexInfo
	exported     *[]service.DocumentsRequest
	exportDocs   []bson.Raw
	exportFailAt int
	imported     int
	taskList     []tasks.Task

	revisions *[]string       // revisions received by UpdateDocument
	deny      map[string]bool // connection ids the principal may not use
	buckets   []string
	listing   service.GridFSListing
	fileBody  string
	kvKeys    []kv.KeyInfo
	kvNodes   []kv.Node
	kvValue   kv.Value
	kvOut     string
	cqlPage   cql.Page
	cqlTabs   []cql.Table
	cbPage    cb.Page
	// recordHealth records every health check in writes.
	recordHealth bool
	file         service.GridFSFile
}

func (f fakeBackend) CreateDatabase(_ context.Context, _, database, first string) error {
	f.record("createdb:" + database + ":" + first)
	return f.err
}

func (f fakeBackend) DropDatabase(_ context.Context, _, database string) error {
	f.record("dropdb:" + database)
	return f.err
}

func (f fakeBackend) CreateCollection(_ context.Context, _, _, collection string) error {
	f.record("createcoll:" + collection)
	return f.err
}

func (f fakeBackend) DropCollection(_ context.Context, _, _, collection string) error {
	f.record("dropcoll:" + collection)
	return f.err
}

func (f fakeBackend) RenameCollection(_ context.Context, _, _, from, to string) error {
	f.record("rename:" + from + ">" + to)
	return f.err
}

func (f fakeBackend) DeleteMatching(_ context.Context, _, _, _, filter string) (int64, error) {
	f.record("deletematching:" + filter)
	return 2, f.err
}

func (f fakeBackend) Indexes(context.Context, string, string, string) ([]service.IndexInfo, error) {
	return f.indexes, nil
}

func (f fakeBackend) CreateIndex(_ context.Context, _, _, _, keys string) (string, error) {
	f.record("createindex:" + keys)
	return "idx", f.err
}

func (f fakeBackend) DropIndex(_ context.Context, _, _, _, index string) error {
	f.record("dropindex:" + index)
	return f.err
}

func (f fakeBackend) StartCopy(_ context.Context, request service.CopyRequest) (int, error) {
	f.record(fmt.Sprintf("copy:%+v", request))
	return 1, f.err
}

func (f fakeBackend) Tasks(service.Principal) []tasks.Task { return f.taskList }

func (f fakeBackend) CancelTask(_ service.Principal, id int) bool {
	f.record(fmt.Sprintf("cancel:%d", id))
	return true
}

func (f fakeBackend) Export(_ context.Context, _, _, _ string, request service.DocumentsRequest, fn func(bson.Raw) error) error {
	if f.exported != nil {
		*f.exported = append(*f.exported, request)
	}
	for index, document := range f.exportDocs {
		if f.exportFailAt > 0 && index == f.exportFailAt {
			return errors.New("cursor died")
		}
		// Hand out a reused buffer, as a real cursor does.
		buffer := append(bson.Raw(nil), document...)
		if err := fn(buffer); err != nil {
			return err
		}
		for i := range buffer {
			buffer[i] = 0
		}
	}
	return f.err
}

func (f fakeBackend) Import(_ context.Context, _, _, _ string, data []byte) (int, error) {
	f.record("import:" + string(data))
	return f.imported, f.err
}

func (f fakeBackend) record(entry string) {
	if f.writes != nil {
		*f.writes = append(*f.writes, entry)
	}
}

func (f fakeBackend) Document(_ context.Context, _, _, _, id string) (bson.Raw, error) {
	if f.document == nil {
		return nil, f.err
	}
	return f.document(id)
}

func (f fakeBackend) AddDocument(_ context.Context, _, _, _, text string) error {
	f.record("add:" + text)
	return f.err
}

func (f fakeBackend) UpdateDocument(_ context.Context, _, _, _, id, text, format, revision string) error {
	f.record("update:" + id + ":" + format + ":" + text)
	if f.revisions != nil {
		*f.revisions = append(*f.revisions, revision)
	}
	return f.err
}

func (f fakeBackend) DeleteDocument(_ context.Context, _, _, _, id string) error {
	f.record("delete:" + id)
	return f.err
}

func (f fakeBackend) Databases(context.Context, string) ([]string, error) {
	return f.databases, f.err
}

func (f fakeBackend) Collections(context.Context, string, string) ([]string, error) {
	return f.collections, f.err
}

func (f fakeBackend) Documents(_ context.Context, _, _, _ string, request service.DocumentsRequest) (service.DocumentsResult, error) {
	if f.documents == nil {
		return service.DocumentsResult{}, f.err
	}
	return f.documents(request)
}

func (f fakeBackend) VisibleConnections(service.Principal) []service.ConnectionView {
	views := make([]service.ConnectionView, 0, len(f.connections))
	for _, c := range f.connections {
		if c.ID == "" {
			c.ID = c.Name
		}
		fixed := c.Name == "env"
		views = append(views, service.ConnectionView{Connection: c, Fixed: fixed, Mine: !fixed, CanEdit: !fixed, CanDelete: !fixed})
	}
	return views
}

func (f fakeBackend) SetAgentAccess(service.Principal, string, string) error { return nil }

func (f fakeBackend) AllConnections(pr service.Principal) ([]service.ConnectionView, error) {
	if !pr.Admin {
		return nil, service.ErrNotAllowed
	}
	return f.VisibleConnections(pr), nil
}

func (f fakeBackend) CanUse(_ service.Principal, id string) bool { return !f.deny[id] }

func (f fakeBackend) ConnectionName(id string) string { return id }

func (f fakeBackend) ConnectionKind(id string) string {
	for _, c := range f.connections {
		if c.ID == id || c.Name == id {
			return c.EffectiveKind()
		}
	}
	return config.KindMongo
}

func (f fakeBackend) SQLSchemas(context.Context, string) ([]string, error) {
	return []string{"main"}, f.err
}

func (f fakeBackend) SQLRead(_ context.Context, _, _, _ string, request sqldb.ReadRequest) (sqldb.Result, error) {
	if f.sqlRead != nil {
		return f.sqlRead(request)
	}
	return sqldb.Result{}, f.err
}

func (f fakeBackend) SQLDescribe(context.Context, string, string, string) (sqldb.TableInfo, error) {
	return f.sqlInfo, f.err
}

func (f fakeBackend) SQLConsole(_ context.Context, _ string, request sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) {
	f.record(fmt.Sprintf("sqlconsole:%q:confirmed=%v:check=%v:ro=%v:nodelete=%v", request.SQL, request.Confirmed, request.CheckOnly, request.ReadOnly, request.NoDelete))
	if f.console != nil {
		return f.console(request)
	}
	return sqldb.ConsoleResult{}, f.err
}

func (f fakeBackend) SQLDump(_ context.Context, _ string, w io.Writer, request sqldb.DumpRequest) error {
	f.record(fmt.Sprintf("sqldump:%+v", request))
	if f.dump != nil {
		return f.dump(w)
	}
	_, _ = io.WriteString(w, "-- dump\n")
	return f.err
}

func (f fakeBackend) SQLApplyChanges(_ context.Context, _, _, _ string, changes []sqldb.RowChange) error {
	for _, change := range changes {
		f.record(fmt.Sprintf("apply:%v delete=%v values=%v original=%v", change.Key, change.Delete, change.Values, change.Original))
	}
	return f.err
}

func (f fakeBackend) SQLGraph(_ context.Context, _, schema string) (sqldb.SchemaGraph, error) {
	f.record("sqlgraph:" + schema)
	return f.graph, f.err
}

func (f fakeBackend) PreviewPipeline(_ context.Context, _, _, _ string, stages []service.PipelineStage) (service.PipelineRun, error) {
	f.record(fmt.Sprintf("pipeline:%+v", stages))
	if f.pipeline != nil {
		return f.pipeline(stages)
	}
	return service.PipelineRun{Stages: make([]service.StageResult, len(stages))}, f.err
}

func (f fakeBackend) QueryJSON(request service.DocumentsRequest) (service.QueryJSON, error) {
	f.record(fmt.Sprintf("queryjson:%s|%s", request.Query, request.Order))
	return service.QueryJSON{Filter: `{"a": 1}`, Limit: 10}, f.err
}

func (f fakeBackend) SQLSelect(_ context.Context, _, schema, table string, request sqldb.ReadRequest) (string, error) {
	f.record(fmt.Sprintf("sqlselect:%s.%s:%+v", schema, table, request))
	return `SELECT * FROM "` + table + `" LIMIT 100`, f.err
}

func (f fakeBackend) SQLReferencedBy(_ context.Context, _, schema, table string) ([]sqldb.Reference, error) {
	f.record(fmt.Sprintf("sqlreferencedby:%s.%s", schema, table))
	return f.references, f.err
}

func (f fakeBackend) SQLExportQuery(_ context.Context, _, text, format string, w io.Writer) error {
	f.record(fmt.Sprintf("sqlexportquery:%s:%s", format, text))
	if f.err != nil {
		return f.err
	}
	_, err := io.WriteString(w, "a\n1\n")
	return err
}

func (f fakeBackend) SQLImportCSV(_ context.Context, _, schema, table string, input io.Reader, options sqldb.ImportOptions) (sqldb.ImportResult, error) {
	data, _ := io.ReadAll(input)
	f.record(fmt.Sprintf("sqlimport:%s.%s:%+v:%q", schema, table, options, data))
	if f.err != nil {
		return sqldb.ImportResult{}, f.err
	}
	return sqldb.ImportResult{Rows: 2, DryRun: options.DryRun}, nil
}

func (f fakeBackend) SQLExport(_ context.Context, _, schema, table string, request sqldb.ReadRequest, format string, w io.Writer) error {
	f.record(fmt.Sprintf("sqlexport:%s.%s:%s:%+v", schema, table, format, request))
	if f.err != nil {
		return f.err
	}
	_, err := io.WriteString(w, "id\n1\n")
	return err
}

func (f fakeBackend) SQLColumnTypes(context.Context, string) ([]string, error) {
	return []string{"integer", "text"}, f.err
}

func (f fakeBackend) SQLPreviewTable(_ context.Context, _ string, spec sqldb.TableSpec) (string, error) {
	f.record(fmt.Sprintf("sqlpreview:%+v", spec))
	if f.ddlErr != nil {
		return "", f.ddlErr
	}
	return "CREATE TABLE " + spec.Name, f.err
}

func (f fakeBackend) SQLCreateTable(_ context.Context, _ string, spec sqldb.TableSpec) (string, error) {
	f.record(fmt.Sprintf("sqlcreate:%+v", spec))
	return "CREATE TABLE " + spec.Name, errors.Join(f.ddlErr, f.err)
}

func (f fakeBackend) SQLDropTable(_ context.Context, _, schema, table string) error {
	f.record("sqldrop:" + schema + "." + table)
	return f.err
}

func (f fakeBackend) PlanSQLCopy(_ context.Context, request service.SQLCopyRequest) (sqldb.CopyPlan, error) {
	f.record(fmt.Sprintf("sqlplan:%+v", request))
	return sqldb.CopyPlan{}, f.err
}

func (f fakeBackend) StartSQLCopy(_ context.Context, request service.SQLCopyRequest) (int, error) {
	f.record(fmt.Sprintf("sqlcopy:%+v", request))
	return 1, f.err
}

func (f fakeBackend) SQLDatabases(context.Context, string) ([]sqldb.DatabaseInfo, error) {
	return f.sqlDatabases, f.err
}

func (f fakeBackend) SQLCreateDatabase(_ context.Context, _, name string) error {
	f.record("sqlcreatedb:" + name)
	return f.err
}

func (f fakeBackend) SQLDropDatabase(_ context.Context, _, name string) error {
	f.record("sqldropdb:" + name)
	return f.err
}

func (f fakeBackend) AddDerivedConnection(_ service.Principal, source, database string) error {
	f.record("derive:" + source + ":" + database)
	return f.err
}

func (f fakeBackend) CreateSQLiteDatabase(_ service.Principal, c config.Connection) error {
	f.record("createsqlite:" + c.URI)
	return f.err
}

func (f fakeBackend) DeleteSQLiteDatabase(_ service.Principal, id string) error {
	f.record("deletesqlite:" + id)
	return f.err
}

func (f fakeBackend) SQLColumns(context.Context, string, string, string) (sqldb.TableInfo, error) {
	return f.sqlInfo, f.err
}

func (f fakeBackend) SQLRow(context.Context, string, string, string, map[string]string) (sqldb.Row, error) {
	return f.sqlRow, f.err
}

func (f fakeBackend) SQLInsert(_ context.Context, _, _, table string, values map[string]sqldb.FieldValue) error {
	f.record(fmt.Sprintf("sqlinsert:%s:%v", table, values))
	return f.err
}

func (f fakeBackend) SQLUpdate(_ context.Context, _, _, table string, key map[string]string, revision string, values map[string]sqldb.FieldValue) error {
	f.record(fmt.Sprintf("sqlupdate:%s:%v:%s:%v", table, key, revision, values))
	return f.err
}

func (f fakeBackend) SQLDelete(_ context.Context, _, _, table string, key map[string]string) error {
	f.record(fmt.Sprintf("sqldelete:%s:%v", table, key))
	return f.err
}

func (f fakeBackend) SQLTables(context.Context, string, string) ([]sqldb.Table, error) {
	return f.sqlTables, f.err
}

func (f fakeBackend) Ping(ctx context.Context, name string) error {
	if f.ping == nil {
		return nil
	}
	return f.ping(ctx, name)
}

func (f fakeBackend) Healthy(context.Context) error {
	if f.recordHealth {
		f.record("healthy")
	}
	return f.healthy
}

// client is an HTTP client with a cookie jar that never follows redirects.
type client struct {
	t      *testing.T
	server *httptest.Server
	http   *http.Client
}

func newClient(t *testing.T, backend fakeBackend, opts web.Options) *client {
	t.Helper()
	server := httptest.NewServer(web.New(backend, opts))
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, server: server, http: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *client) do(method, path string, header http.Header, form url.Values) (*http.Response, string) {
	c.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	request, err := http.NewRequest(method, c.server.URL+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for key, values := range header {
		request.Header[key] = values
	}
	response, err := c.http.Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	var text strings.Builder
	buffer := make([]byte, 4096)
	for {
		n, readErr := response.Body.Read(buffer)
		text.Write(buffer[:n])
		if readErr != nil {
			break
		}
	}
	return response, text.String()
}

func (c *client) get(path string) (*http.Response, string) {
	return c.do(http.MethodGet, path, nil, nil)
}

func csrfFrom(t *testing.T, page string) string {
	t.Helper()
	match := regexp.MustCompile(`<input[^>]*name="_csrf"[^>]*>`).FindString(page)
	value := regexp.MustCompile(`value="([^"]+)"`).FindStringSubmatch(match)
	if value == nil {
		t.Fatalf("no csrf token in %s", page)
	}
	return value[1]
}

func expectStatus(t *testing.T, response *http.Response, want int) {
	t.Helper()
	if response.StatusCode != want {
		t.Fatalf("status = %d, want %d", response.StatusCode, want)
	}
}

func TestIndexRedactsCredentialsAndServesHTMX(t *testing.T) {
	c := newClient(t, fakeBackend{connections: []config.Connection{{Name: "dev", URI: "mongodb://user:secret@host:27017"}}}, web.Options{})

	response, body := c.get("/")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, `hx-post="/c/dev/ping"`) || !strings.Contains(body, "X-CSRF-Token") {
		t.Fatalf("index = %s", body)
	}
	if strings.Contains(body, "secret") {
		t.Fatalf("index leaks the password: %s", body)
	}
	response, script := c.get("/static/htmx.min.js")
	expectStatus(t, response, http.StatusOK)
	if script == "" {
		t.Fatal("empty htmx asset")
	}
}

func TestPingNeedsCSRFAndReportsStatus(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code int
		body string
	}{
		{"ok", nil, http.StatusOK, "ok"},
		{"unknown", service.ErrUnknownConnection, http.StatusNotFound, "unreachable"},
		{"down", errors.New("dial tcp secret-host: refused"), http.StatusOK, "unreachable"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := newClient(t, fakeBackend{ping: func(context.Context, string) error { return test.err }}, web.Options{})
			_, page := c.get("/")
			token := regexp.MustCompile(`&#34;X-CSRF-Token&#34;:&#34;([^&]+)&#34;|&quot;X-CSRF-Token&quot;:&quot;([^&]+)&quot;`).FindStringSubmatch(page)
			if token == nil {
				t.Fatalf("no token in %s", page)
			}
			value := token[1] + token[2]
			response, body := c.do(http.MethodPost, "/c/dev/ping", http.Header{"X-Csrf-Token": {value}}, nil)
			if response.StatusCode != test.code || body != test.body {
				t.Fatalf("ping = %d %q, want %d %q", response.StatusCode, body, test.code, test.body)
			}
		})
	}
}

func TestCSRFRejectsMissingOrWrongToken(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{})
	c.get("/")
	response, _ := c.do(http.MethodPost, "/c/dev/ping", nil, nil)
	expectStatus(t, response, http.StatusForbidden)
	response, _ = c.do(http.MethodPost, "/c/dev/ping", http.Header{"X-Csrf-Token": {"wrong"}}, nil)
	expectStatus(t, response, http.StatusForbidden)
	// No session at all.
	fresh := newClient(t, fakeBackend{}, web.Options{})
	response, _ = fresh.do(http.MethodPost, "/c/dev/ping", http.Header{"X-Csrf-Token": {""}}, nil)
	expectStatus(t, response, http.StatusForbidden)
}

func TestHealth(t *testing.T) {
	t.Run("default path ok", func(t *testing.T) {
		response, body := newClient(t, fakeBackend{}, web.Options{}).get("/status")
		expectStatus(t, response, http.StatusOK)
		if body != "{\"status\":\"ok\"}\n" {
			t.Fatalf("body = %q", body)
		}
	})
	t.Run("configured path replaces the default", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, web.Options{HealthPath: "/healthz"})
		response, _ := c.get("/healthz")
		expectStatus(t, response, http.StatusOK)
		response, _ = c.get("/status")
		expectStatus(t, response, http.StatusNotFound)
	})
	t.Run("answers are cached", func(t *testing.T) {
		var calls []string
		c := newClient(t, fakeBackend{writes: &calls, recordHealth: true}, web.Options{})
		c.get("/status")
		c.get("/status")
		if len(calls) != 1 {
			t.Errorf("backend checked %d times for two requests: %v", len(calls), calls)
		}
	})
	t.Run("503 without MongoDB", func(t *testing.T) {
		response, body := newClient(t, fakeBackend{healthy: service.ErrUnhealthy}, web.Options{}).get("/status")
		expectStatus(t, response, http.StatusServiceUnavailable)
		if !strings.Contains(body, `"status":"error"`) {
			t.Fatalf("body = %q", body)
		}
	})
}

func (f fakeBackend) GridFSBuckets(context.Context, string, string) ([]string, error) {
	return f.buckets, f.err
}

func (f fakeBackend) GridFSFiles(context.Context, string, string, string, int64) (service.GridFSListing, error) {
	return f.listing, f.err
}

func (f fakeBackend) GridFSDownload(_ context.Context, _, _, _, id string, start func(service.GridFSFile), w io.Writer) error {
	if f.err != nil {
		return f.err
	}
	start(f.file)
	_, err := io.WriteString(w, f.fileBody)
	return err
}

func (f fakeBackend) GridFSUpload(_ context.Context, _, _, bucket, filename, contentType string, source io.Reader) error {
	data, _ := io.ReadAll(source)
	f.record("upload:" + bucket + ":" + filename + ":" + contentType + ":" + string(data))
	return f.err
}

func (f fakeBackend) GridFSDelete(_ context.Context, _, _, bucket, id string) error {
	f.record("deletefile:" + bucket + ":" + id)
	return f.err
}

func (f fakeBackend) CreateBucket(_ context.Context, _, _, bucket string) error {
	f.record("createbucket:" + bucket)
	return f.err
}

func (f fakeBackend) DropBucket(_ context.Context, _, _, bucket string) error {
	f.record("dropbucket:" + bucket)
	return f.err
}

func (f fakeBackend) IsFixed(name string) bool { return name == "env" }

func (f fakeBackend) AddConnection(_ service.Principal, c config.Connection) error {
	f.record(fmt.Sprintf("addconn:%s:%s:%v:%v", c.Name, c.URI, c.ReadOnly, c.Shared))
	if c.SSH != nil {
		f.record(fmt.Sprintf("addssh:%s@%s:%d:%s", c.SSH.User, c.SSH.Host, c.SSH.Port, c.SSH.Auth))
	}
	return f.err
}

func (f fakeBackend) UpdateConnectionTunnel(_ service.Principal, id, uri string, readOnly, shared bool, change *service.TunnelChange) error {
	f.record(fmt.Sprintf("updateconn:%s:%s:%v:%v", id, uri, readOnly, shared))
	if change != nil && change.Enabled {
		f.record(fmt.Sprintf("updatessh:%s@%s:%d", change.Config.User, change.Config.Host, change.Config.Port))
	}
	return f.err
}

func (f fakeBackend) RemoveConnection(_ service.Principal, id string) error {
	f.record("removeconn:" + id)
	return f.err
}

// scriptBook is an in-memory stand-in for the script store.
type scriptBook struct {
	history []service.ScriptView
	saved   []service.ScriptView
}

func (f fakeBackend) SQLSearch(_ context.Context, _, query string) (sqldb.SearchResult, error) {
	if query == "" {
		return sqldb.SearchResult{}, f.err
	}
	return sqldb.SearchResult{Hits: []sqldb.Hit{{Schema: "main", Table: "users"}, {Schema: "main", Table: "users", Column: "name"}}}, f.err
}

func (f fakeBackend) SQLVocabulary(context.Context, string) (sqldb.Vocabulary, error) {
	return sqldb.Vocabulary{Tables: []string{"users"}, Columns: map[string][]string{"users": {"id", "name"}}}, f.err
}

func (f fakeBackend) ScriptsAvailable() bool { return f.scripts != nil }

func (f fakeBackend) RecordConsoleRun(_ service.Principal, _, sql string) error {
	f.scripts.history = append([]service.ScriptView{{ID: fmt.Sprintf("h%d", len(f.scripts.history)), SQL: sql}}, f.scripts.history...)
	return nil
}

func (f fakeBackend) ConsoleHistory(service.Principal, string) ([]service.ScriptView, error) {
	if f.scripts == nil {
		return nil, nil
	}
	return f.scripts.history, nil
}

func (f fakeBackend) ClearConsoleHistory(service.Principal, string) error {
	f.scripts.history = nil
	return nil
}

func (f fakeBackend) ConsoleScripts(service.Principal, string) ([]service.ScriptView, error) {
	if f.scripts == nil {
		return nil, nil
	}
	return f.scripts.saved, nil
}

func (f fakeBackend) SaveConsoleScript(_ service.Principal, _, name, sql string) (service.ScriptView, error) {
	if name == "" {
		return service.ScriptView{}, fmt.Errorf("%w: give the script a name", store.ErrScriptInvalid)
	}
	script := service.ScriptView{ID: fmt.Sprintf("s%d", len(f.scripts.saved)), Name: name, SQL: sql}
	f.scripts.saved = append(f.scripts.saved, script)
	return script, nil
}

func (f fakeBackend) ConsoleScript(_ service.Principal, _, id string) (service.ScriptView, error) {
	if f.scripts != nil {
		for _, list := range [][]service.ScriptView{f.scripts.saved, f.scripts.history} {
			for _, script := range list {
				if script.ID == id {
					return script, nil
				}
			}
		}
	}
	return service.ScriptView{}, store.ErrScriptNotFound
}

func (f fakeBackend) DeleteConsoleScript(_ service.Principal, _, id string) error {
	for index, script := range f.scripts.saved {
		if script.ID == id {
			f.scripts.saved = append(f.scripts.saved[:index], f.scripts.saved[index+1:]...)
		}
	}
	return nil
}

func scriptView(id, name, sql string) service.ScriptView {
	return service.ScriptView{ID: id, Name: name, SQL: sql}
}

func (f fakeBackend) StorageList(_ context.Context, conn, dir string) ([]storage.Entry, error) {
	f.record("storlist:" + conn + ":" + dir)
	return f.entries, f.err
}

func (f fakeBackend) StorageOpen(_ context.Context, conn, file string) (io.ReadCloser, int64, error) {
	f.record("storopen:" + conn + ":" + file)
	if f.err != nil {
		return nil, 0, f.err
	}
	return io.NopCloser(strings.NewReader(f.fileBody)), int64(len(f.fileBody)), nil
}

func (f fakeBackend) StoragePut(_ context.Context, conn, dir, name string, r io.Reader, _ int64, replace bool) error {
	body, _ := io.ReadAll(r)
	f.record(fmt.Sprintf("storput:%s:%s:%s:%s", conn, dir, name, body))
	return f.err
}

func (f fakeBackend) StartFileCopy(_ context.Context, request service.FileCopyRequest) (int, error) {
	f.record(fmt.Sprintf("filecopy:%+v", request))
	return 1, f.err
}

func (f fakeBackend) StorageMkdir(_ context.Context, conn, dir, name string) error {
	f.record("stormkdir:" + conn + ":" + dir + ":" + name)
	return f.err
}

func (f fakeBackend) StorageRemove(_ context.Context, conn, target string) error {
	f.record("storrm:" + conn + ":" + target)
	return f.err
}

func (f fakeBackend) StorageRename(_ context.Context, conn, target, name string) error {
	f.record("storrename:" + conn + ":" + target + ":" + name)
	return f.err
}

func (f fakeBackend) KVInfo(_ context.Context, conn string) (map[string]map[string]string, error) {
	f.record("kvinfo:" + conn)
	return map[string]map[string]string{"server": {"redis_version": "7.2.0"}, "keyspace": {"db0": "keys=3"}}, f.err
}

func (f fakeBackend) KVTree(_ context.Context, conn, prefix string) ([]kv.Node, bool, error) {
	f.record("kvtree:" + conn + ":" + prefix)
	return f.kvNodes, false, f.err
}

func (f fakeBackend) KVScan(_ context.Context, conn, pattern string, cursor uint64) ([]kv.KeyInfo, uint64, error) {
	f.record(fmt.Sprintf("kvscan:%s:%s:%d", conn, pattern, cursor))
	return f.kvKeys, 0, f.err
}

func (f fakeBackend) KVGet(_ context.Context, conn, name string) (kv.Value, error) {
	f.record("kvget:" + conn + ":" + name)
	return f.kvValue, f.err
}

func (f fakeBackend) KVSetString(_ context.Context, conn, name, value string, keep bool) error {
	f.record(fmt.Sprintf("kvset:%s:%s:%s:%v", conn, name, value, keep))
	return f.err
}

func (f fakeBackend) KVHashSet(_ context.Context, conn, name, field, value string) error {
	f.record("kvhset:" + conn + ":" + name + ":" + field + ":" + value)
	return f.err
}

func (f fakeBackend) KVHashDelete(_ context.Context, conn, name, field string) error {
	f.record("kvhdel:" + conn + ":" + name + ":" + field)
	return f.err
}

func (f fakeBackend) KVSetTTL(_ context.Context, conn, name string, ttl time.Duration) error {
	f.record(fmt.Sprintf("kvttl:%s:%s:%s", conn, name, ttl))
	return f.err
}

func (f fakeBackend) KVCreate(_ context.Context, conn, name, value string, ttl time.Duration) error {
	f.record(fmt.Sprintf("kvcreate:%s:%s:%s:%s", conn, name, value, ttl))
	return f.err
}

func (f fakeBackend) KVDelete(_ context.Context, conn, name string) error {
	f.record("kvdel:" + conn + ":" + name)
	return f.err
}

func (f fakeBackend) KVDeletePrefix(_ context.Context, conn, prefix string) (int, error) {
	f.record("kvdelprefix:" + conn + ":" + prefix)
	return 2, f.err
}

func (f fakeBackend) KVExec(_ context.Context, conn, line string) (string, error) {
	f.record("kvexec:" + conn + ":" + line)
	return f.kvOut, f.err
}

func (f fakeBackend) CQLKeyspaces(_ context.Context, conn string) ([]string, error) {
	f.record("cqlks:" + conn)
	return []string{"shop"}, f.err
}

func (f fakeBackend) CQLTables(_ context.Context, conn, keyspace string) ([]cql.Table, error) {
	f.record("cqltables:" + conn + ":" + keyspace)
	return f.cqlTabs, f.err
}

func (f fakeBackend) CQLDescribe(_ context.Context, conn, keyspace, table string) (cql.Structure, error) {
	f.record("cqldescribe:" + conn + ":" + keyspace + "." + table)
	return cql.Structure{Keyspace: keyspace, Table: table, Columns: []cql.Column{{Name: "id", Type: "uuid", Kind: "partition key"}}}, f.err
}

func (f fakeBackend) CQLRead(_ context.Context, conn, keyspace, table, cursor string) (cql.Page, error) {
	f.record("cqlread:" + conn + ":" + keyspace + "." + table + ":" + cursor)
	return f.cqlPage, f.err
}

func (f fakeBackend) CQLExec(_ context.Context, conn, text string) (cql.Page, error) {
	f.record("cqlexec:" + conn + ":" + text)
	return f.cqlPage, f.err
}

func (f fakeBackend) CBKeyspaces(_ context.Context, conn string) ([]cb.Keyspace, error) {
	f.record("cbks:" + conn)
	return []cb.Keyspace{{Bucket: "demo", Scope: "shop", Collection: "orders"}}, f.err
}

func (f fakeBackend) CBRead(_ context.Context, conn, bucket, scope, collection, cursor string) (cb.Page, error) {
	f.record("cbread:" + conn + ":" + bucket + "." + scope + "." + collection + ":" + cursor)
	return f.cbPage, f.err
}

func (f fakeBackend) CBExec(_ context.Context, conn, text string) (cb.Page, error) {
	f.record("cbexec:" + conn + ":" + text)
	return f.cbPage, f.err
}

func (f fakeBackend) RemoveConnectionsOf(owner string) error {
	f.record("removeconnectionsof:" + owner)
	return f.err
}

func TestResponsesCarryHardeningHeaders(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{SecureCookies: true})
	response, _ := c.get("/")
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "same-origin", "Cache-Control": "no-store",
	} {
		if got := response.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if csp := response.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("Content-Security-Policy = %q", csp)
	}
	if response.Header.Get("Strict-Transport-Security") == "" {
		t.Error("no HSTS with secure cookies")
	}
	static, _ := c.get("/static/app.css")
	if static.Header.Get("Cache-Control") == "no-store" {
		t.Error("static files must stay cacheable")
	}
}

func TestBodyLimitAlsoAppliesBehindABasePath(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{BaseURL: "/m/", MaxBodyBytes: 100})
	response, _ := c.do(http.MethodPost, "/m/c/dev/ping", http.Header{"X-Csrf-Token": {"x"}}, url.Values{"a": {strings.Repeat("x", 1000)}})
	if response.StatusCode == http.StatusOK {
		t.Errorf("an oversized body was accepted: %d", response.StatusCode)
	}
}
