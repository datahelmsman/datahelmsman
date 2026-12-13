// Package web is the HTTP layer: routing, middleware and htmx fragment handlers.
package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

//go:embed static
var staticFiles embed.FS

// Backend is what the web layer needs from the service layer.
type Backend interface {
	Connections() []config.Connection
	Ping(ctx context.Context, name string) error
	Healthy(ctx context.Context) error
	Databases(ctx context.Context, conn string) ([]string, error)
	Collections(ctx context.Context, conn, database string) ([]string, error)
	Documents(ctx context.Context, conn, database, collection string, request service.DocumentsRequest) (service.DocumentsResult, error)
	Document(ctx context.Context, conn, database, collection, id string) (bson.Raw, error)
	AddDocument(ctx context.Context, conn, database, collection, text string) error
	UpdateDocument(ctx context.Context, conn, database, collection, id, text, format string) error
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
	GridFSUpload(ctx context.Context, conn, database, bucket, filename, contentType string, source io.Reader) error
	GridFSDelete(ctx context.Context, conn, database, bucket, id string) error
	CreateBucket(ctx context.Context, conn, database, bucket string) error
	DropBucket(ctx context.Context, conn, database, bucket string) error
	StartCopy(ctx context.Context, request service.CopyRequest) (int, error)
	IsFixed(name string) bool
	AddConnection(connection config.Connection) error
	UpdateConnection(name, uri string, readOnly bool) error
	RemoveConnection(name string) error
	Tasks() []tasks.Task
	CancelTask(id int) bool
}

// Options configure the HTTP handler.
type Options struct {
	// Auth is config.AuthNone, config.AuthBasic or config.AuthForm.
	Auth               string
	Username, Password string
	// BaseURL is the path prefix, starting and ending with "/". Empty means "/".
	BaseURL string
	// HealthPath is the unauthenticated health endpoint. Empty means "/status".
	HealthPath string
	// ReadOnly refuses every write request; NoDelete refuses deletes only.
	ReadOnly, NoDelete bool
	// MaxBodyBytes caps request bodies (and so imports); 0 means 64 MiB.
	MaxBodyBytes int64
	// MaxPropSize is the encoded size above which a table cell shows a marker.
	MaxPropSize int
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
}

// New returns the HTTP handler for the application.
func New(backend Backend, opts Options) http.Handler {
	if opts.BaseURL == "" {
		opts.BaseURL = "/"
	}
	if opts.HealthPath == "" {
		opts.HealthPath = "/status"
	}
	if opts.Auth == "" {
		opts.Auth = config.AuthNone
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
		sessions: newSessionStore(opts.Now, opts.BaseURL),
		signIn:   newRateLimiter(opts.Now, 15*time.Minute, 10, "Too many sign-in attempts. Please wait before trying again."),
		signPage: newRateLimiter(opts.Now, 15*time.Minute, 100, "Too many requests. Please wait before trying again."),
	}
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err) // the embedded directory exists at compile time
	}

	// Routes behind the gate. Patterns are relative to the base URL.
	app := http.NewServeMux()
	app.HandleFunc("GET /{$}", server.index)
	app.HandleFunc("POST /c/{conn}/ping", server.ping)
	app.HandleFunc("GET /c/{conn}/edit", server.editConnectionPage)
	app.HandleFunc("POST /connections", server.writable(server.addConnection))
	app.HandleFunc("PUT /c/{conn}", server.writable(server.updateConnection))
	app.HandleFunc("DELETE /c/{conn}", server.writable(server.removeConnection))
	app.HandleFunc("GET /c/{conn}/{$}", server.databases)
	app.HandleFunc("GET /c/{conn}/db/{db}", server.collections)
	app.HandleFunc("GET /c/{conn}/db/{db}/{coll}", server.collection)
	app.HandleFunc("GET /c/{conn}/db/{db}/{coll}/export", server.export(exportLines))
	app.HandleFunc("GET /c/{conn}/db/{db}/{coll}/expArr", server.export(exportArray))
	app.HandleFunc("GET /c/{conn}/db/{db}/{coll}/expCsv", server.export(exportCSV))
	app.HandleFunc("GET /c/{conn}/db/{db}/{coll}/{id}", server.document)
	app.HandleFunc("POST /c/{conn}/db/{db}/{coll}/import", server.writable(server.importFile))
	// Every route that changes data goes through writable, which enforces
	// read-only and no-delete mode on the server rather than hiding buttons.
	app.HandleFunc("POST /c/{conn}/{$}", server.writable(server.createDatabase))
	app.HandleFunc("DELETE /c/{conn}/db/{db}", server.writable(server.dropDatabase))
	app.HandleFunc("POST /c/{conn}/db/{db}", server.writable(server.createCollection))
	app.HandleFunc("PUT /c/{conn}/db/{db}/{coll}", server.writable(server.renameCollection))
	app.HandleFunc("DELETE /c/{conn}/db/{db}/{coll}", server.writable(server.dropCollection))
	app.HandleFunc("POST /c/{conn}/db/{db}/{coll}/delete-matching", server.writable(server.deleteMatching))
	app.HandleFunc("POST /c/{conn}/db/{db}/{coll}/indexes", server.writable(server.createIndex))
	app.HandleFunc("DELETE /c/{conn}/db/{db}/{coll}/indexes/{name}", server.writable(server.dropIndex))
	app.HandleFunc("GET /c/{conn}/gridfs/{db}/{bucket}", server.bucket)
	app.HandleFunc("GET /c/{conn}/gridfs/{db}/{bucket}/{id}", server.gridfsDownload)
	app.HandleFunc("POST /c/{conn}/gridfs/{db}", server.writable(server.createBucket))
	app.HandleFunc("POST /c/{conn}/gridfs/{db}/{bucket}", server.writable(server.gridfsUpload))
	app.HandleFunc("DELETE /c/{conn}/gridfs/{db}/{bucket}", server.writable(server.dropBucket))
	app.HandleFunc("DELETE /c/{conn}/gridfs/{db}/{bucket}/{id}", server.writable(server.gridfsDelete))
	app.HandleFunc("POST /c/{conn}/copy", server.writable(server.startCopy))
	app.HandleFunc("GET /tasks", server.tasksPage)
	app.HandleFunc("GET /tasks/list", server.tasksList)
	app.HandleFunc("POST /tasks/{id}/cancel", server.cancelTask)
	app.HandleFunc("POST /c/{conn}/db/{db}/{coll}", server.writable(server.addDocument))
	app.HandleFunc("PUT /c/{conn}/db/{db}/{coll}/{id}", server.writable(server.updateDocument))
	app.HandleFunc("DELETE /c/{conn}/db/{db}/{coll}/{id}", server.writable(server.deleteDocument))

	root := http.NewServeMux()
	// Reachable without credentials, so probes work on a protected instance.
	root.HandleFunc("GET "+opts.HealthPath, server.health)
	root.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	if opts.Auth == config.AuthForm {
		root.HandleFunc("GET /login", server.signPage.wrap(server.loginPage))
		root.HandleFunc("POST /login", server.signIn.wrap(server.login))
		root.HandleFunc("GET /logout", server.signPage.wrap(server.logout))
	}
	root.Handle("/", server.gate(server.csrf(app)))

	if opts.BaseURL == "/" {
		return root
	}
	prefix := strings.TrimSuffix(opts.BaseURL, "/")
	return http.StripPrefix(prefix, root)
}

// url builds a redirect target from the configured base only, never from the
// request, so a caller cannot influence where others are sent.
func (s *Server) url(path string) string {
	return s.opts.BaseURL + strings.TrimPrefix(path, "/")
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	if err := s.backend.Healthy(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "error", "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// gate enforces the configured authentication strategy.
func (s *Server) gate(next http.Handler) http.Handler {
	switch s.opts.Auth {
	case config.AuthBasic:
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, pass, ok := r.BasicAuth()
			if !ok || !s.credentialsMatch(user, pass) {
				w.Header().Set("WWW-Authenticate", `Basic realm="go-mymongo-admin", charset="UTF-8"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	case config.AuthForm:
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			session := s.sessions.load(r)
			if session == nil || !s.sessions.authenticated(session) {
				http.Redirect(w, r, s.url("login"), http.StatusFound)
				return
			}
			next.ServeHTTP(w, r)
		})
	default:
		return next
	}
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

// credentialsMatch compares in constant time; hashing first hides the length.
func (s *Server) credentialsMatch(user, pass string) bool {
	userSum, wantUser := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(s.opts.Username))
	passSum, wantPass := sha256.Sum256([]byte(pass)), sha256.Sum256([]byte(s.opts.Password))
	userOK := subtle.ConstantTimeCompare(userSum[:], wantUser[:])
	passOK := subtle.ConstantTimeCompare(passSum[:], wantPass[:])
	return userOK&passOK == 1
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	session := s.sessions.get(w, r)
	page := ui.Page(s.opts.BaseURL, "Sign in", session.CSRF, ui.SignIn(s.url("login"), session.CSRF, s.sessions.takeFlash(session)))
	render(w, http.StatusOK, page.Render())
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	session := s.sessions.load(r)
	if session == nil || !tokensMatch(session.CSRF, requestToken(r)) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	if !s.credentialsMatch(r.PostFormValue("username"), r.PostFormValue("password")) {
		s.sessions.setFlash(session, "Invalid username or password.")
		http.Redirect(w, r, s.url("login"), http.StatusFound)
		return
	}
	fresh := s.sessions.regenerate(w, r)
	s.sessions.authenticate(fresh)
	http.Redirect(w, r, s.url("/"), http.StatusFound)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.sessions.destroy(r)
	http.Redirect(w, r, s.url("login"), http.StatusFound)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	connections := s.backend.Connections()
	rows := make([]ui.ConnectionRow, 0, len(connections))
	for _, connection := range connections {
		row := ui.ConnectionRow{Name: connection.Name, URI: connection.Redacted(), ReadOnly: connection.ReadOnly, Fixed: s.backend.IsFixed(connection.Name)}
		if !s.opts.ReadOnly && !row.Fixed {
			row.EditURL = s.connURL(connection.Name) + "edit"
			if !s.opts.NoDelete {
				row.DeleteAction = strings.TrimSuffix(s.connURL(connection.Name), "/")
			}
		}
		rows = append(rows, row)
	}
	add := ""
	if !s.opts.ReadOnly {
		add = s.url("connections")
	}
	s.page(w, r, http.StatusOK, "Connections", ui.Connections(s.opts.BaseURL, rows, add))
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
