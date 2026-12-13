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

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

const (
	testUser = "form-user"
	testPass = "form-pass"
)

type fakeBackend struct {
	connections []config.Connection
	ping        func(ctx context.Context, name string) error
	healthy     error
	databases   []string
	collections []string
	documents   func(request service.DocumentsRequest) (service.DocumentsResult, error)
	err         error

	document     func(id string) (bson.Raw, error)
	writes       *[]string // records "op:args" for write calls
	indexes      []service.IndexInfo
	exported     *[]service.DocumentsRequest
	exportDocs   []bson.Raw
	exportFailAt int
	imported     int
	taskList     []tasks.Task

	buckets  []string
	listing  service.GridFSListing
	fileBody string
	file     service.GridFSFile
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

func (f fakeBackend) Tasks() []tasks.Task { return f.taskList }

func (f fakeBackend) CancelTask(id int) bool {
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

func (f fakeBackend) UpdateDocument(_ context.Context, _, _, _, id, text, format string) error {
	f.record("update:" + id + ":" + format + ":" + text)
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

func (f fakeBackend) Connections() []config.Connection { return f.connections }

func (f fakeBackend) Ping(ctx context.Context, name string) error {
	if f.ping == nil {
		return nil
	}
	return f.ping(ctx, name)
}

func (f fakeBackend) Healthy(context.Context) error { return f.healthy }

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

func (c *client) signIn(user, pass string) *http.Response {
	c.t.Helper()
	_, page := c.get("/login")
	response, _ := c.do(http.MethodPost, "/login", nil, url.Values{"username": {user}, "password": {pass}, "_csrf": {csrfFrom(c.t, page)}})
	return response
}

func formOptions() web.Options {
	return web.Options{Auth: config.AuthForm, Username: testUser, Password: testPass}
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
	t.Run("503 without MongoDB", func(t *testing.T) {
		response, body := newClient(t, fakeBackend{healthy: service.ErrUnhealthy}, web.Options{}).get("/status")
		expectStatus(t, response, http.StatusServiceUnavailable)
		if !strings.Contains(body, `"status":"error"`) {
			t.Fatalf("body = %q", body)
		}
	})
	t.Run("reachable on a protected instance", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, web.Options{Auth: config.AuthBasic, Username: testUser, Password: testPass})
		response, _ := c.get("/status")
		expectStatus(t, response, http.StatusOK)
		response, _ = c.get("/")
		expectStatus(t, response, http.StatusUnauthorized)
	})
}

func TestBasicAuth(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{Auth: config.AuthBasic, Username: testUser, Password: testPass})
	response, _ := c.get("/")
	expectStatus(t, response, http.StatusUnauthorized)
	if response.Header.Get("WWW-Authenticate") == "" {
		t.Fatal("missing challenge")
	}
	request, _ := http.NewRequest(http.MethodGet, c.server.URL+"/", nil)
	request.SetBasicAuth(testUser, testPass)
	good, err := c.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = good.Body.Close()
	expectStatus(t, good, http.StatusOK)
}

func TestFormGate(t *testing.T) {
	t.Run("anonymous visitor is sent to the sign-in page", func(t *testing.T) {
		response, _ := newClient(t, fakeBackend{}, formOptions()).get("/")
		expectStatus(t, response, http.StatusFound)
		if got := response.Header.Get("Location"); got != "/login" {
			t.Fatalf("Location = %q", got)
		}
	})
	t.Run("sign-in page has the password manager hints", func(t *testing.T) {
		response, body := newClient(t, fakeBackend{}, formOptions()).get("/login")
		expectStatus(t, response, http.StatusOK)
		for _, want := range []string{`name="username"`, `autocomplete="current-password"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s in %s", want, body)
			}
		}
	})
	t.Run("correct sign-in lets the visitor in", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, formOptions())
		expectStatus(t, c.signIn(testUser, testPass), http.StatusFound)
		response, _ := c.get("/")
		expectStatus(t, response, http.StatusOK)
	})
	t.Run("wrong sign-in keeps the visitor out and shows a message", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, formOptions())
		response := c.signIn(testUser, "wrong")
		expectStatus(t, response, http.StatusFound)
		if got := response.Header.Get("Location"); got != "/login" {
			t.Fatalf("Location = %q", got)
		}
		response, _ = c.get("/")
		expectStatus(t, response, http.StatusFound)
		_, page := c.get("/login")
		if !strings.Contains(page, "Invalid username or password.") {
			t.Fatalf("no flash in %s", page)
		}
	})
	t.Run("sign-in without a CSRF token is refused", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, formOptions())
		c.get("/login")
		response, _ := c.do(http.MethodPost, "/login", nil, url.Values{"username": {testUser}, "password": {testPass}})
		expectStatus(t, response, http.StatusForbidden)
	})
	t.Run("logout signs the visitor out", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, formOptions())
		c.signIn(testUser, testPass)
		response, _ := c.get("/logout")
		expectStatus(t, response, http.StatusFound)
		response, _ = c.get("/")
		expectStatus(t, response, http.StatusFound)
	})
	t.Run("sign-in issues a new session id", func(t *testing.T) {
		c := newClient(t, fakeBackend{}, formOptions())
		c.get("/login")
		base, _ := url.Parse(c.server.URL)
		before := c.http.Jar.Cookies(base)
		c.signIn(testUser, testPass)
		after := c.http.Jar.Cookies(base)
		if len(before) != 1 || len(after) != 1 || before[0].Value == after[0].Value {
			t.Fatalf("session cookie not rotated: %v -> %v", before, after)
		}
	})
	t.Run("sessions are HttpOnly and SameSite", func(t *testing.T) {
		response, _ := newClient(t, fakeBackend{}, formOptions()).get("/login")
		cookies := response.Cookies()
		if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
			t.Fatalf("cookies = %+v", cookies)
		}
	})
}

func TestSignInRateLimit(t *testing.T) {
	now := time.Now()
	opts := formOptions()
	opts.Now = func() time.Time { return now }
	c := newClient(t, fakeBackend{}, opts)
	_, page := c.get("/login")
	form := url.Values{"username": {testUser}, "password": {"wrong"}, "_csrf": {csrfFrom(t, page)}}
	for attempt := 1; attempt <= 10; attempt++ {
		response, _ := c.do(http.MethodPost, "/login", nil, form)
		expectStatus(t, response, http.StatusFound)
	}
	response, _ := c.do(http.MethodPost, "/login", nil, form)
	expectStatus(t, response, http.StatusTooManyRequests)

	now = now.Add(16 * time.Minute)
	response, _ = c.do(http.MethodPost, "/login", nil, form)
	expectStatus(t, response, http.StatusFound)
}

func TestBaseURLRedirectsStayOnTheConfiguredBase(t *testing.T) {
	opts := formOptions()
	opts.BaseURL = "/mongo/"
	c := newClient(t, fakeBackend{}, opts)
	response, _ := c.get("/mongo/")
	expectStatus(t, response, http.StatusFound)
	if got := response.Header.Get("Location"); got != "/mongo/login" {
		t.Fatalf("Location = %q", got)
	}
	_, page := c.get("/mongo/login")
	_ = csrfFrom(t, page)
	for _, attempt := range []string{"//evil.example.com/x", "/%2f%2fevil.example.com/x", "/mongo/..//evil.example.com"} {
		response, _ := c.get(attempt)
		// A redirect may clean the path, but must stay a same-host absolute path.
		if location := response.Header.Get("Location"); location != "" && (!strings.HasPrefix(location, "/") || strings.HasPrefix(location, "//")) {
			t.Fatalf("%s redirected off-host to %q", attempt, location)
		}
	}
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

func (f fakeBackend) AddConnection(c config.Connection) error {
	f.record(fmt.Sprintf("addconn:%s:%s:%v", c.Name, c.URI, c.ReadOnly))
	return f.err
}

func (f fakeBackend) UpdateConnection(name, uri string, readOnly bool) error {
	f.record(fmt.Sprintf("updateconn:%s:%s:%v", name, uri, readOnly))
	return f.err
}

func (f fakeBackend) RemoveConnection(name string) error {
	f.record("removeconn:" + name)
	return f.err
}
