// Package web is the HTTP layer: routing, middleware and htmx fragment handlers.
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/cb"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/cql"
	"github.com/datahelmsman/datahelmsman/internal/kv"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

//go:embed static
var staticFiles embed.FS

// Backend is what the web layer needs from the service layer.
type Backend interface {
	VisibleConnections(pr service.Principal) []service.ConnectionView
	AllConnections(pr service.Principal) ([]service.ConnectionView, error)
	SetAgentAccess(pr service.Principal, id, level string) error
	CanUse(pr service.Principal, id string) bool
	ConnectionName(id string) string
	ConnectionKind(id string) string
	SQLSchemas(ctx context.Context, conn string) ([]string, error)
	SQLTables(ctx context.Context, conn, schema string) ([]sqldb.Table, error)
	SQLRead(ctx context.Context, conn, schema, table string, request sqldb.ReadRequest) (sqldb.Result, error)
	SQLDescribe(ctx context.Context, conn, schema, table string) (sqldb.TableInfo, error)
	SQLColumns(ctx context.Context, conn, schema, table string) (sqldb.TableInfo, error)
	SQLConsole(ctx context.Context, conn string, request sqldb.ConsoleRequest) (sqldb.ConsoleResult, error)
	SQLColumnTypes(ctx context.Context, conn string) ([]string, error)
	SQLDump(ctx context.Context, conn string, w io.Writer, request sqldb.DumpRequest) error
	SQLReferencedBy(ctx context.Context, conn, schema, table string) ([]sqldb.Reference, error)
	SQLExportQuery(ctx context.Context, conn, text, format string, w io.Writer) error
	SQLImportCSV(ctx context.Context, conn, schema, table string, input io.Reader, options sqldb.ImportOptions) (sqldb.ImportResult, error)
	SQLExport(ctx context.Context, conn, schema, table string, request sqldb.ReadRequest, format string, w io.Writer) error
	SQLPreviewTable(ctx context.Context, conn string, spec sqldb.TableSpec) (string, error)
	SQLCreateTable(ctx context.Context, conn string, spec sqldb.TableSpec) (string, error)
	SQLDropTable(ctx context.Context, conn, schema, table string) error
	PlanSQLCopy(ctx context.Context, request service.SQLCopyRequest) (sqldb.CopyPlan, error)
	StartSQLCopy(ctx context.Context, request service.SQLCopyRequest) (int, error)
	SQLDatabases(ctx context.Context, conn string) ([]sqldb.DatabaseInfo, error)
	SQLCreateDatabase(ctx context.Context, conn, name string) error
	SQLDropDatabase(ctx context.Context, conn, name string) error
	AddDerivedConnection(pr service.Principal, sourceID, database string) error
	CreateSQLiteDatabase(pr service.Principal, c config.Connection) error
	DeleteSQLiteDatabase(pr service.Principal, id string) error
	SQLRow(ctx context.Context, conn, schema, table string, key map[string]string) (sqldb.Row, error)
	SQLInsert(ctx context.Context, conn, schema, table string, values map[string]sqldb.FieldValue) error
	SQLUpdate(ctx context.Context, conn, schema, table string, key map[string]string, revision string, values map[string]sqldb.FieldValue) error
	SQLDelete(ctx context.Context, conn, schema, table string, key map[string]string) error
	SQLApplyChanges(ctx context.Context, conn, schema, table string, changes []sqldb.RowChange) error
	Ping(ctx context.Context, name string) error
	Healthy(ctx context.Context) error
	Databases(ctx context.Context, conn string) ([]string, error)
	Collections(ctx context.Context, conn, database string) ([]string, error)
	SQLVocabulary(ctx context.Context, conn string) (sqldb.Vocabulary, error)
	SQLSearch(ctx context.Context, conn, query string) (sqldb.SearchResult, error)
	ScriptsAvailable() bool
	RecordConsoleRun(pr service.Principal, conn, sql string) error
	ConsoleHistory(pr service.Principal, conn string) ([]service.ScriptView, error)
	ClearConsoleHistory(pr service.Principal, conn string) error
	ConsoleScripts(pr service.Principal, conn string) ([]service.ScriptView, error)
	SaveConsoleScript(pr service.Principal, conn, name, sql string) (service.ScriptView, error)
	ConsoleScript(pr service.Principal, conn, id string) (service.ScriptView, error)
	DeleteConsoleScript(pr service.Principal, conn, id string) error
	PreviewPipeline(ctx context.Context, conn, database, collection string, stages []service.PipelineStage) (service.PipelineRun, error)
	QueryJSON(request service.DocumentsRequest) (service.QueryJSON, error)
	SQLGraph(ctx context.Context, conn, schema string) (sqldb.SchemaGraph, error)
	SQLSelect(ctx context.Context, conn, schema, table string, request sqldb.ReadRequest) (string, error)
	Documents(ctx context.Context, conn, database, collection string, request service.DocumentsRequest) (service.DocumentsResult, error)
	Document(ctx context.Context, conn, database, collection, id string) (bson.Raw, error)
	AddDocument(ctx context.Context, conn, database, collection, text string) error
	UpdateDocument(ctx context.Context, conn, database, collection, id, text, format, revision string) error
	DeleteDocument(ctx context.Context, conn, database, collection, id string) error
	Export(ctx context.Context, conn, database, collection string, request service.DocumentsRequest, fn func(bson.Raw) error) error
	Import(ctx context.Context, conn, database, collection string, data []byte) (int, error)
	CreateDatabase(ctx context.Context, conn, database, firstCollection string) error
	DropDatabase(ctx context.Context, conn, database string) error
	CreateCollection(ctx context.Context, conn, database, collection string) error
	DropCollection(ctx context.Context, conn, database, collection string) error
	RenameCollection(ctx context.Context, conn, database, from, to string) error
	DeleteMatching(ctx context.Context, conn, database, collection, filter string) (int64, error)
	Indexes(ctx context.Context, conn, database, collection string) ([]service.IndexInfo, error)
	CreateIndex(ctx context.Context, conn, database, collection, keys string) (string, error)
	DropIndex(ctx context.Context, conn, database, collection, index string) error
	GridFSBuckets(ctx context.Context, conn, database string) ([]string, error)
	GridFSFiles(ctx context.Context, conn, database, bucket string, skip int64) (service.GridFSListing, error)
	GridFSDownload(ctx context.Context, conn, database, bucket, id string, start func(service.GridFSFile), w io.Writer) error
	KVInfo(ctx context.Context, conn string) (map[string]map[string]string, error)
	KVTree(ctx context.Context, conn, prefix string) ([]kv.Node, bool, error)
	KVScan(ctx context.Context, conn, pattern string, cursor uint64) ([]kv.KeyInfo, uint64, error)
	KVGet(ctx context.Context, conn, name string) (kv.Value, error)
	KVCreate(ctx context.Context, conn, name, value string, ttl time.Duration) error
	KVSetString(ctx context.Context, conn, name, value string, keepTTL bool) error
	KVHashSet(ctx context.Context, conn, name, field, value string) error
	KVHashDelete(ctx context.Context, conn, name, field string) error
	KVSetTTL(ctx context.Context, conn, name string, ttl time.Duration) error
	KVDelete(ctx context.Context, conn, name string) error
	KVDeletePrefix(ctx context.Context, conn, prefix string) (int, error)
	CBKeyspaces(ctx context.Context, conn string) ([]cb.Keyspace, error)
	CBRead(ctx context.Context, conn, bucket, scope, collection, cursor string) (cb.Page, error)
	CBExec(ctx context.Context, conn, text string) (cb.Page, error)
	CQLKeyspaces(ctx context.Context, conn string) ([]string, error)
	CQLTables(ctx context.Context, conn, keyspace string) ([]cql.Table, error)
	CQLDescribe(ctx context.Context, conn, keyspace, table string) (cql.Structure, error)
	CQLRead(ctx context.Context, conn, keyspace, table, cursor string) (cql.Page, error)
	CQLExec(ctx context.Context, conn, text string) (cql.Page, error)
	KVExec(ctx context.Context, conn, line string) (string, error)
	StorageList(ctx context.Context, conn, dir string) ([]storage.Entry, error)
	StorageOpen(ctx context.Context, conn, file string) (io.ReadCloser, int64, error)
	StoragePut(ctx context.Context, conn, dir, name string, r io.Reader, size int64, replace bool) error
	StorageMkdir(ctx context.Context, conn, dir, name string) error
	StorageRemove(ctx context.Context, conn, target string) error
	StorageRename(ctx context.Context, conn, target, name string) error
	StartFileCopy(ctx context.Context, request service.FileCopyRequest) (int, error)
	GridFSUpload(ctx context.Context, conn, database, bucket, filename, contentType string, source io.Reader) error
	GridFSDelete(ctx context.Context, conn, database, bucket, id string) error
	CreateBucket(ctx context.Context, conn, database, bucket string) error
	DropBucket(ctx context.Context, conn, database, bucket string) error
	StartCopy(ctx context.Context, request service.CopyRequest) (int, error)
	IsFixed(name string) bool
	AddConnection(pr service.Principal, connection config.Connection) error
	UpdateConnectionTunnel(pr service.Principal, id, uri string, readOnly, shared bool, change *service.TunnelChange) error
	RemoveConnection(pr service.Principal, id string) error
	RemoveConnectionsOf(owner string) error
	Tasks(pr service.Principal) []tasks.Task
	CancelTask(pr service.Principal, id int) bool
}

// Options configure the HTTP handler.
type Options struct {
	// Accounts authenticates users. Nil disables authentication; only tests
	// run that way, main always provides it.
	Accounts *auth.Service
	// AllowRegistration shows the registration link; the service enforces it.
	AllowRegistration bool
	// TwoFactor offers TOTP in the UI; it needs the encryption box.
	TwoFactor bool
	// Passkeys offers WebAuthn sign-in; the Accounts service must be configured for it.
	Passkeys bool
	// PublicOrigin is the origin passkeys are bound to (scheme://host[:port]).
	// Pages opened under another address cannot use passkeys and say so.
	PublicOrigin string
	// SecureCookies marks the session cookie Secure (https behind a proxy).
	SecureCookies bool
	// BaseURL is the path prefix, starting and ending with "/". Empty means "/".
	BaseURL string
	// TrustedProxy keys the rate limits by the last X-Forwarded-For entry; set
	// it only behind a reverse proxy that appends the client address.
	TrustedProxy bool
	// HealthPath is the unauthenticated health endpoint. Empty means "/status".
	HealthPath string
	// ReadOnly refuses every write request; NoDelete refuses deletes only.
	ReadOnly, NoDelete bool
	// MaxBodyBytes caps request bodies (and so imports); 0 means 64 MiB.
	MaxBodyBytes int64
	// MaxPropSize is the encoded size above which a table cell shows a marker.
	MaxPropSize int
	// Desktop switches on the single-user desktop mode; nil is the server mode.
	Desktop *Desktop
	// Agents serves the agents of one user over HTTP, at /mcp with their token.
	// Nil switches that off; the desktop app uses a local socket instead.
	Agents func(userID string) http.Handler
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Server wires routes to a Backend.
type Server struct {
	backend  Backend
	opts     Options
	sessions *sessionStore
	signIn   *rateLimiter // strict: bounds credential guessing
	signPage *rateLimiter // loose: bounds sessions an anonymous caller can allocate
	// healthAt and healthErr cache the last health check.
	healthMu  sync.Mutex
	healthAt  time.Time
	healthErr error
	// app serves the routes behind the gate; saving an export into a storage
	// runs the export request through it.
	app http.Handler
}

// New returns the HTTP handler for the application.
func New(backend Backend, opts Options) http.Handler {
	if opts.BaseURL == "" {
		opts.BaseURL = "/"
	}
	if opts.HealthPath == "" {
		opts.HealthPath = "/status"
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 64 << 20
	}
	if opts.MaxPropSize <= 0 {
		opts.MaxPropSize = 100 * 1000
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	server := &Server{
		backend:  backend,
		opts:     opts,
		sessions: newSessionStore(opts.Now, opts.BaseURL, opts.SecureCookies),
		signIn:   newRateLimiter(opts.Now, 15*time.Minute, 10, "Too many sign-in attempts. Please wait before trying again.", opts.TrustedProxy),
		signPage: newRateLimiter(opts.Now, 15*time.Minute, 100, "Too many requests. Please wait before trying again.", opts.TrustedProxy),
	}
	if opts.Desktop != nil && opts.Desktop.Embedded {
		server.sessions.fixed = &Session{ID: "embedded", CSRF: randomToken(), Authenticated: true, UserID: opts.Desktop.UserID,
			expires: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	}
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err) // the embedded directory exists at compile time
	}

	// Routes behind the gate. Patterns are relative to the base URL.
	app := http.NewServeMux()
	// Every route below /c/{conn} first checks that the user may use that
	// connection. Managing a connection itself is checked by the service.
	route := func(pattern string, handler http.HandlerFunc) {
		if strings.Contains(pattern, "/c/{conn}") && !managesConnection(pattern) {
			handler = server.withConnection(handler)
		}
		app.HandleFunc(pattern, handler)
	}
	route("GET /{$}", server.index)
	if opts.Accounts != nil {
		route("POST /logout", server.logout)
		route("GET /account", server.accountPage)
		route("POST /account/password", server.changePassword)
		route("POST /account/passkeys/begin", server.passkeyRegisterBegin)
		route("POST /account/passkeys/finish", server.passkeyRegisterFinish)
		route("DELETE /account/passkeys/{id}", server.deletePasskey)
		if opts.Agents != nil {
			route("POST /account/agent-token", server.newAgentToken)
			route("POST /account/agent-token/revoke", server.revokeAgentToken)
		}
		route("POST /account/2fa/setup", server.setupTOTP)
		route("POST /account/2fa/enable", server.enableTOTP)
		route("POST /account/2fa/disable", server.disableTOTP)
		route("POST /account/2fa/recovery", server.newRecoveryCodes)
		route("GET /admin/connections", server.adminOnly(server.adminConnectionsPage))
		route("GET /admin/users", server.adminOnly(server.usersPage))
		route("POST /admin/users/{id}/{action}", server.adminOnly(server.userAction))
		route("DELETE /admin/users/{id}", server.adminOnly(server.deleteUser))
	}
	route("POST /c/{conn}/ping", server.ping)
	route("GET /c/{conn}/edit", server.editConnectionPage)
	route("POST /connections", server.writable(server.addConnection))
	route("PUT /c/{conn}", server.writable(server.updateConnection))
	route("DELETE /c/{conn}", server.writable(server.removeConnection))
	route("GET /c/{conn}/{$}", server.connectionHome)
	route("GET /c/{conn}/tree", server.connTree)
	route("GET /c/{conn}/keys", server.kvKeys)
	route("GET /c/{conn}/key", server.kvKey)
	route("GET /c/{conn}/kvinfo", server.kvInfoPage)
	route("GET /c/{conn}/kvtree", server.kvTree)
	route("GET /c/{conn}/cbtree", server.cbTree)
	route("GET /c/{conn}/cbcollection", server.cbCollection)
	route("GET /c/{conn}/cbconsole", server.cbConsolePanel)
	route("POST /c/{conn}/cbconsole", server.cbConsole)
	route("GET /c/{conn}/cqltree", server.cqlTree)
	route("GET /c/{conn}/cqltable", server.cqlTable)
	route("GET /c/{conn}/cqlconsole", server.cqlConsolePanel)
	route("POST /c/{conn}/cqlconsole", server.cqlConsole)
	route("GET /c/{conn}/kvconsole", server.kvConsolePanel)
	route("POST /c/{conn}/kvconsole", server.kvConsole)
	route("POST /c/{conn}/key", server.writable(server.kvCreate))
	route("PUT /c/{conn}/key", server.writable(server.kvSet))
	route("POST /c/{conn}/key/ttl", server.writable(server.kvSetTTL))
	route("POST /c/{conn}/key/hash", server.writable(server.kvHashSet))
	route("DELETE /c/{conn}/key/hash", server.writable(server.kvHashDelete))
	route("DELETE /c/{conn}/key", server.writable(server.kvDelete))
	route("DELETE /c/{conn}/keys", server.writable(server.kvDeletePrefix))
	route("GET /c/{conn}/mongotree/{db}", server.mongoTree)
	route("GET /c/{conn}/sqltree/{schema}", server.sqlTree)
	route("GET /c/{conn}/new-table", server.sqlNewTablePage)
	route("POST /c/{conn}/new-table", server.writable(server.sqlNewTable))
	route("DELETE /c/{conn}/sql/{schema}/{table}", server.writable(server.sqlDropTable))
	route("GET /c/{conn}/databases", server.sqlDatabasesPage)
	route("POST /c/{conn}/databases", server.writable(server.sqlCreateDatabase))
	route("DELETE /c/{conn}/databases/{name}", server.writable(server.sqlDropDatabase))
	route("POST /c/{conn}/databases/{name}/connect", server.writable(server.sqlConnectDatabase))
	route("DELETE /c/{conn}/file", server.writable(server.deleteSQLiteFile))
	route("GET /c/{conn}/console", server.sqlConsolePage)
	route("GET /c/{conn}/erd/{schema}", server.sqlDiagram)
	route("GET /c/{conn}/dump", server.sqlDump)
	route("GET /c/{conn}/sql-copy", server.sqlCopyPage)
	route("POST /c/{conn}/sql-copy", server.writable(server.sqlCopy))
	route("GET /c/{conn}/sql/{schema}/{table}/dump", server.sqlDump)
	route("GET /c/{conn}/sql/{schema}/{table}/export", server.sqlExport)
	route("GET /c/{conn}/sql/{schema}/{table}/snippet", server.sqlSnippet)
	route("GET /c/{conn}/sql/{schema}/{table}/import", server.sqlImportForm)
	route("POST /c/{conn}/sql/{schema}/{table}/import", server.writable(server.sqlImport))
	route("POST /c/{conn}/console", server.sqlConsoleRun)
	route("POST /c/{conn}/console/export", server.sqlConsoleExport)
	route("GET /c/{conn}/console/words", server.sqlWords)
	route("GET /c/{conn}/search", server.sqlSearch)
	route("GET /c/{conn}/diff", server.sqlDiff)
	route("POST /c/{conn}/console/scripts", server.sqlSaveScript)
	route("DELETE /c/{conn}/console/scripts/{id}", server.sqlDeleteScript)
	route("DELETE /c/{conn}/console/history", server.sqlClearHistory)
	route("GET /c/{conn}/sql/{schema}/{table}", server.sqlTable)
	route("GET /c/{conn}/sql/{schema}/{table}/new", server.sqlNewForm)
	route("POST /c/{conn}/sql/{schema}/{table}/rows", server.writable(server.sqlInsert))
	route("GET /c/{conn}/sql/{schema}/{table}/row", server.sqlRowForm)
	route("PUT /c/{conn}/sql/{schema}/{table}/row", server.writable(server.sqlUpdate))
	route("GET /c/{conn}/sql/{schema}/{table}/bulk", server.sqlBulkForm)
	route("POST /c/{conn}/sql/{schema}/{table}/bulk", server.writable(server.sqlBulkApply))
	route("DELETE /c/{conn}/sql/{schema}/{table}/row", server.writable(server.sqlDelete))
	route("GET /c/{conn}/db/{db}", server.collections)
	route("GET /c/{conn}/db/{db}/{coll}", server.collection)
	route("GET /c/{conn}/db/{db}/{coll}/export", server.export(exportLines))
	route("GET /c/{conn}/db/{db}/{coll}/expArr", server.export(exportArray))
	route("GET /c/{conn}/db/{db}/{coll}/expCsv", server.export(exportCSV))
	route("GET /c/{conn}/db/{db}/{coll}/snippet", server.mongoSnippet)
	route("GET /c/{conn}/db/{db}/{coll}/query", server.collectionQuery)
	route("GET /c/{conn}/db/{db}/{coll}/pipeline", server.pipeline)
	route("POST /c/{conn}/db/{db}/{coll}/pipeline", server.pipeline)
	route("GET /c/{conn}/db/{db}/{coll}/{id}", server.document)
	route("POST /c/{conn}/db/{db}/{coll}/import", server.writable(server.importFile))
	// Every route that changes data goes through writable, which enforces
	// read-only and no-delete mode on the server rather than hiding buttons.
	route("POST /c/{conn}/{$}", server.writable(server.createDatabase))
	route("DELETE /c/{conn}/db/{db}", server.writable(server.dropDatabase))
	route("POST /c/{conn}/db/{db}", server.writable(server.createCollection))
	route("PUT /c/{conn}/db/{db}/{coll}", server.writable(server.renameCollection))
	route("DELETE /c/{conn}/db/{db}/{coll}", server.writable(server.dropCollection))
	route("POST /c/{conn}/db/{db}/{coll}/delete-matching", server.removes(server.deleteMatching))
	route("POST /c/{conn}/db/{db}/{coll}/indexes", server.writable(server.createIndex))
	route("DELETE /c/{conn}/db/{db}/{coll}/indexes/{name}", server.writable(server.dropIndex))
	route("GET /c/{conn}/files/copy", server.fileCopyPage)
	route("POST /c/{conn}/files/copy", server.writable(server.fileCopy))
	route("GET /c/{conn}/save-to-storage", server.saveToStoragePage)
	route("POST /c/{conn}/save-to-storage", server.writable(server.saveToStorage))
	route("GET /c/{conn}/files", server.filesPage)
	route("GET /c/{conn}/files/view", server.fileView)
	route("GET /c/{conn}/files/raw", server.fileRaw)
	route("GET /c/{conn}/filetree", server.fileTree)
	route("POST /c/{conn}/files/upload", server.writable(server.fileUpload))
	route("POST /c/{conn}/files/mkdir", server.writable(server.fileMkdir))
	route("PUT /c/{conn}/files", server.writable(server.fileRename))
	route("DELETE /c/{conn}/files", server.writable(server.fileDelete))
	route("GET /c/{conn}/gridfs/{db}/{bucket}", server.bucket)
	route("GET /c/{conn}/gridfs/{db}/{bucket}/{id}", server.gridfsDownload)
	route("POST /c/{conn}/gridfs/{db}", server.writable(server.createBucket))
	route("POST /c/{conn}/gridfs/{db}/{bucket}", server.writable(server.gridfsUpload))
	route("DELETE /c/{conn}/gridfs/{db}/{bucket}", server.writable(server.dropBucket))
	route("DELETE /c/{conn}/gridfs/{db}/{bucket}/{id}", server.writable(server.gridfsDelete))
	route("POST /c/{conn}/copy", server.writable(server.startCopy))
	route("GET /tasks", server.tasksPage)
	route("GET /tasks/list", server.tasksList)
	route("POST /tasks/{id}/cancel", server.cancelTask)
	route("POST /c/{conn}/db/{db}/{coll}", server.writable(server.addDocument))
	route("PUT /c/{conn}/db/{db}/{coll}/{id}", server.writable(server.updateDocument))
	route("DELETE /c/{conn}/db/{db}/{coll}/{id}", server.writable(server.deleteDocument))

	server.app = app
	root := http.NewServeMux()
	// Reachable without credentials, so probes work on a protected instance.
	root.HandleFunc("GET "+opts.HealthPath, server.health)
	root.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	if opts.Accounts != nil {
		root.HandleFunc("GET /login", server.signPage.wrap(server.loginPage))
		root.HandleFunc("POST /login", smallBody(server.signIn.wrap(server.login)))
		root.HandleFunc("GET /login/2fa", server.signPage.wrap(server.secondFactorPage))
		root.HandleFunc("POST /login/2fa", smallBody(server.signIn.wrap(server.secondFactor)))
		root.HandleFunc("POST /login/passkey/begin", smallBody(server.signIn.wrap(server.passkeyLoginBegin)))
		root.HandleFunc("POST /login/passkey/finish", smallBody(server.signIn.wrap(server.passkeyLoginFinish)))
		root.HandleFunc("GET /register", server.signPage.wrap(server.registerPage))
		root.HandleFunc("POST /register", smallBody(server.signIn.wrap(server.register)))
	}
	if opts.Desktop != nil && !opts.Desktop.Embedded {
		root.HandleFunc("GET /desktop/start", server.desktopStart(new(atomic.Bool)))
	}
	if opts.Accounts != nil && opts.Agents != nil {
		root.HandleFunc("/mcp", server.agentEndpoint)
	}
	root.Handle("/", server.gate(server.csrf(app)))

	handler := limitBody(opts.MaxBodyBytes, root)
	if opts.BaseURL != "/" {
		handler = http.StripPrefix(strings.TrimSuffix(opts.BaseURL, "/"), handler)
	}
	if opts.Desktop != nil && !opts.Desktop.Embedded {
		handler = loopbackOnly(handler)
	}
	return secureHeaders(opts.SecureCookies, opts.BaseURL+"static/", handler)
}

// url builds a redirect target from the configured base only, never from the
// request, so a caller cannot influence where others are sent.
func (s *Server) url(path string) string {
	return s.opts.BaseURL + strings.TrimPrefix(path, "/")
}

// healthTTL is how long a health answer is reused: the endpoint is public and
// a check dials every configured server.
const healthTTL = 10 * time.Second

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	s.healthMu.Lock()
	if s.healthAt.IsZero() || s.opts.Now().Sub(s.healthAt) >= healthTTL {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		s.healthErr = s.backend.Healthy(ctx)
		cancel()
		s.healthAt = s.opts.Now()
		if s.healthErr != nil {
			slog.Warn("health check failed", "error", s.healthErr)
		}
	}
	err := s.healthErr
	s.healthMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "error"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// csrf rejects state-changing requests without the session's token, given as
// the X-CSRF-Token header (set globally for htmx) or a _csrf form field.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxBodyBytes)
		session := s.sessions.load(r)
		if session == nil || !tokensMatch(session.CSRF, requestToken(r)) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requestToken(r *http.Request) string {
	if token := r.Header.Get("X-CSRF-Token"); token != "" {
		return token
	}
	return r.PostFormValue("_csrf")
}

func tokensMatch(want, got string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	rows := s.connectionRows(s.backend.VisibleConnections(s.principal(r)))
	add := ""
	if !s.opts.ReadOnly {
		add = s.url("connections")
	}
	s.workspace(w, r, http.StatusOK, "Connections", ui.Connections(s.opts.BaseURL, rows, add, s.opts.Desktop != nil, s.offersAgents()))
}

func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	err := s.backend.Ping(r.Context(), r.PathValue("conn"))
	status := http.StatusOK
	if errors.Is(err, service.ErrUnknownConnection) {
		status = http.StatusNotFound
	} else if err != nil {
		slog.Warn("ping failed", "connection", r.PathValue("conn"), "error", err)
	}
	render(w, status, ui.PingResult(err).Render())
}

func render(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}
