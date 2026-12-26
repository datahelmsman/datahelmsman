package web_test

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/bootstrap"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

// Two SQLite files: preview, then copy one schema into the other.
func TestDesktopCopiesBetweenSQLiteFiles(t *testing.T) {
	own := t.TempDir()
	open := func(name string, statements ...string) (string, *sql.DB) {
		file := filepath.Join(t.TempDir(), name)
		db, err := sql.Open("sqlite", file)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		for _, statement := range statements {
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
		return file, db
	}
	from, _ := open("from.db", `CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)`, `INSERT INTO items VALUES (1, 'new')`)
	to, target := open("to.db", `CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)`, `INSERT INTO items VALUES (9, 'old')`)

	app, err := bootstrap.Open(config.Config{Dir: own})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	app.Pool.SetSQLiteDir(sqldb.AnyDir)
	user, err := app.LocalUser()
	if err != nil {
		t.Fatal(err)
	}
	principal := service.Principal{ID: user, Admin: true}
	ids := map[string]string{}
	for name, file := range map[string]string{"from": from, "to": to} {
		if err := app.Pool.AddConnection(principal, config.Connection{Kind: config.KindSQLite, Name: name, URI: file}); err != nil {
			t.Fatal(err)
		}
	}
	for _, view := range app.Pool.VisibleConnections(principal) {
		ids[view.Name] = view.ID
	}
	server := httptest.NewServer(web.New(app.Pool, web.Options{
		Accounts: app.Accounts, BaseURL: "/", MaxBodyBytes: 1 << 20,
		Desktop: &web.Desktop{UserID: user, Embedded: true},
	}))
	t.Cleanup(server.Close)

	headers := http.Header{}
	do := func(method, path string, form url.Values) string {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		request.Header = headers.Clone()
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		page, _ := io.ReadAll(response.Body)
		return string(page)
	}
	token := headerToken.FindStringSubmatch(do(http.MethodGet, "/", nil))
	if token == nil {
		t.Fatal("no CSRF token")
	}
	headers = http.Header{"X-Csrf-Token": {token[1]}, "Hx-Request": {"true"}}
	base := "/c/" + ids["from"] + "/sql-copy"
	if body := do(http.MethodGet, base+"?schema=main&table=items", nil); !strings.Contains(body, `name="dest_conn"`) {
		t.Fatalf("form: %s", body)
	}
	form := url.Values{"schema": {"main"}, "table": {""}, "dest_conn": {ids["to"]}}
	if body := do(http.MethodPost, base, form); !strings.Contains(body, "items (1 rows now)") || !strings.Contains(body, "Start copy") {
		t.Fatalf("preview: %s", body)
	}
	var name string
	if err := target.QueryRow(`SELECT name FROM items`).Scan(&name); err != nil || name != "old" {
		t.Fatalf("the preview changed the target: %q %v", name, err)
	}
	form.Set("start", "1")
	form.Set("replace", "on")
	do(http.MethodPost, base, form)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if body := do(http.MethodGet, "/tasks/list", nil); strings.Contains(body, "done") {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("copy did not finish: %s", body)
		}
	}
	if err := target.QueryRow(`SELECT name FROM items`).Scan(&name); err != nil || name != "new" {
		t.Fatalf("copy: %q %v", name, err)
	}
}

// The desktop edition with a real pool: add a folder and work in it.
func TestDesktopBrowsesALocalFolder(t *testing.T) {
	folder, own := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("hello from disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := bootstrap.Open(config.Config{Dir: own})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	app.Pool.AllowLocalFiles(own)
	user, err := app.LocalUser()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(web.New(app.Pool, web.Options{
		Accounts: app.Accounts, BaseURL: "/", MaxBodyBytes: 1 << 20,
		Desktop: &web.Desktop{UserID: user, Embedded: true},
	}))
	t.Cleanup(server.Close)

	var headers http.Header
	do := func(method, path, contentType string, body io.Reader) (int, string) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		request.Header = headers.Clone()
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		page, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(page)
	}

	headers = http.Header{}
	_, page := do(http.MethodGet, "/", "", nil)
	if !strings.Contains(page, `value="local"`) {
		t.Fatal("the desktop form does not offer folders")
	}
	token := headerToken.FindStringSubmatch(page)
	if token == nil {
		t.Fatal("no CSRF token")
	}
	headers = http.Header{"X-Csrf-Token": {token[1]}, "Hx-Request": {"true"}}
	form := url.Values{"kind": {"local"}, "name": {"stuff"}, "uri": {folder}}
	if status, body := do(http.MethodPost, "/connections", "application/x-www-form-urlencoded", strings.NewReader(form.Encode())); status != http.StatusOK {
		t.Fatalf("add: %d %s", status, body)
	}
	_, page = do(http.MethodGet, "/", "", nil)
	id := regexp.MustCompile(`/c/([^/"]+)/edit`).FindStringSubmatch(page)
	if id == nil {
		t.Fatalf("no connection listed: %s", page)
	}
	base := "/c/" + id[1] + "/files"

	if status, body := do(http.MethodGet, base, "", nil); status != http.StatusOK || !strings.Contains(body, "notes.txt") {
		t.Fatalf("list: %d %s", status, body)
	}
	if status, body := do(http.MethodGet, base+"/raw?path=notes.txt", "", nil); status != http.StatusOK || body != "hello from disk" {
		t.Fatalf("download: %d %q", status, body)
	}
	mkdir := url.Values{"path": {""}, "name": {"sub"}}
	do(http.MethodPost, base+"/mkdir", "application/x-www-form-urlencoded", strings.NewReader(mkdir.Encode()))
	if info, err := os.Stat(filepath.Join(folder, "sub")); err != nil || !info.IsDir() {
		t.Fatalf("mkdir: %v", err)
	}
	upload := func(replace bool) string {
		var buffer bytes.Buffer
		writer := multipart.NewWriter(&buffer)
		_ = writer.WriteField("path", "")
		if replace {
			_ = writer.WriteField("replace", "on")
		}
		part, _ := writer.CreateFormFile("filefield", "notes.txt")
		_, _ = part.Write([]byte("uploaded"))
		_ = writer.Close()
		_, body := do(http.MethodPost, base+"/upload", writer.FormDataContentType(), &buffer)
		return body
	}
	if body := upload(false); !strings.Contains(body, "already exists") {
		t.Errorf("upload over a file: %s", body)
	}
	if data, _ := os.ReadFile(filepath.Join(folder, "notes.txt")); string(data) != "hello from disk" {
		t.Fatalf("overwritten unasked: %q", data)
	}
	upload(true)
	if data, _ := os.ReadFile(filepath.Join(folder, "notes.txt")); string(data) != "uploaded" {
		t.Fatalf("replace: %q", data)
	}
	if status, body := do(http.MethodGet, base+"/copy?path=notes.txt", "", nil); status != http.StatusOK || !strings.Contains(body, `name="dest_conn"`) {
		t.Fatalf("copy form: %d %s", status, body)
	}
	copyTo := url.Values{"dest_conn": {id[1]}, "dest_dir": {"sub"}}
	do(http.MethodPost, base+"/copy?path=notes.txt", "application/x-www-form-urlencoded", strings.NewReader(copyTo.Encode()))
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, body := do(http.MethodGet, "/tasks/list", "", nil); strings.Contains(body, "done") {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("copy did not finish: %s", body)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(folder, "sub", "notes.txt")); string(data) != "uploaded" {
		t.Fatalf("copy: %q", data)
	}
	copyTo.Set("dest_dir", "")
	if _, body := do(http.MethodPost, base+"/copy?path=notes.txt", "application/x-www-form-urlencoded", strings.NewReader(copyTo.Encode())); !strings.Contains(body, "outside of what is copied") {
		t.Errorf("copy onto itself: %s", body)
	}
	do(http.MethodDelete, base+"?path=notes.txt", "", nil)
	if _, err := os.Stat(filepath.Join(folder, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("delete: %v", err)
	}
}

// The desktop form sets what agents may do with a connection.
func TestDesktopSetsAgentAccess(t *testing.T) {
	own := t.TempDir()
	app, err := bootstrap.Open(config.Config{Dir: own})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	app.Pool.AllowLocalFiles(own)
	user, err := app.LocalUser()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(web.New(app.Pool, web.Options{
		Accounts: app.Accounts, BaseURL: "/", MaxBodyBytes: 1 << 20,
		Desktop: &web.Desktop{UserID: user, Embedded: true},
	}))
	t.Cleanup(server.Close)
	headers := http.Header{}
	do := func(method, path string, form url.Values) string {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		request.Header = headers.Clone()
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		page, _ := io.ReadAll(response.Body)
		return string(page)
	}
	page := do(http.MethodGet, "/", nil)
	token := headerToken.FindStringSubmatch(page)
	if token == nil || !strings.Contains(page, `name="agent"`) {
		t.Fatal("no CSRF token or agent setting")
	}
	headers = http.Header{"X-Csrf-Token": {token[1]}, "Hx-Request": {"true"}}
	principal := service.Principal{ID: user}
	level := func() (string, string) {
		views := app.Pool.VisibleConnections(principal)
		if len(views) != 1 {
			t.Fatalf("connections: %v", views)
		}
		return views[0].ID, views[0].Agent
	}
	do(http.MethodPost, "/connections", url.Values{"kind": {"local"}, "name": {"data"}, "uri": {t.TempDir()}, "agent": {"read"}})
	id, got := level()
	if got != config.AgentRead {
		t.Fatalf("after adding: %q", got)
	}
	do(http.MethodPut, "/c/"+id, url.Values{"agent": {"write"}})
	if _, got = level(); got != config.AgentWrite {
		t.Fatalf("after editing: %q", got)
	}
	if page = do(http.MethodGet, "/", nil); !strings.Contains(page, "[agents: write]") {
		t.Error("the list does not show the level")
	}
}
