package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestNewTableFormAndModes(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/lite/new-table")
	expectStatus(t, response, 200)
	for _, want := range []string{`name="c0.name" placeholder="column" type="text" value="id"`, `name="c2.type"`, `list="sql-types"`, `value="addrow"`, `value="preview"`, `value="create"`, `name="rows" type="hidden" value="3"`} {
		if !strings.Contains(strings.ReplaceAll(body, "autocomplete=\"off\" ", ""), want) && !strings.Contains(body, want) {
			t.Errorf("editor lacks %q", want)
		}
	}
	headers := hxHeaders(t, c)
	form := url.Values{"schema": {"main"}, "name": {"things"}, "rows": {"3"},
		"c0.name": {"id"}, "c0.type": {"integer"}, "c0.pk": {"on"}, "c0.auto": {"on"},
		"c1.name": {"title"}, "c1.type": {"text"}, "c1.notnull": {"on"}, "c1.default": {"x"}}
	// Add a column keeps the input and appends an empty row.
	form.Set("mode", "addrow")
	_, body = c.do(http.MethodPost, "/c/lite/new-table", headers, form)
	if !strings.Contains(body, `name="c3.name"`) || !strings.Contains(body, `value="title"`) || !strings.Contains(body, `name="rows" type="hidden" value="4"`) {
		t.Errorf("addrow:\n%s", body)
	}
	// Preview shows the SQL and does not create.
	form.Set("mode", "preview")
	_, body = c.do(http.MethodPost, "/c/lite/new-table", headers, form)
	if !strings.Contains(body, "CREATE TABLE things;") || strings.Contains(strings.Join(writes, "\n"), "sqlcreate") {
		t.Errorf("preview: %s / %q", body, writes)
	}
	if !strings.Contains(writes[0], "Columns:[{Name:id Type:integer NotNull:false PK:true AutoIncrement:true Default:} {Name:title Type:text NotNull:true PK:false AutoIncrement:false Default:x}]") {
		t.Errorf("spec: %q", writes[0])
	}
	// Create redirects to the new table.
	form.Set("mode", "create")
	response, _ = c.do(http.MethodPost, "/c/lite/new-table", headers, form)
	if got := response.Header.Get("HX-Redirect"); got != "/c/lite/sql/main/things" {
		t.Errorf("redirect = %q", got)
	}
}

func TestNewTableShowsProblems(t *testing.T) {
	for name, test := range map[string]struct {
		err    error
		status int
		text   string
	}{
		"bad type":     {fmt.Errorf("%w: type %q is not offered", sqldb.ErrBadSpec, "geometry"), http.StatusBadRequest, "not offered"},
		"server error": {fmt.Errorf("%w: relation already exists", sqldb.ErrBadValue), http.StatusBadRequest, "already exists"},
		"read-only":    {sqldb.ErrReadOnly, http.StatusForbidden, "read-only"},
	} {
		backend := sqlBackend()
		backend.ddlErr = test.err
		c := newClient(t, backend, web.Options{})
		headers := hxHeaders(t, c)
		for _, mode := range []string{"preview", "create"} {
			response, body := c.do(http.MethodPost, "/c/lite/new-table", headers, url.Values{"mode": {mode}, "name": {"t"}, "rows": {"1"}, "c0.name": {"a"}, "c0.type": {"geometry"}})
			if response.StatusCode != test.status || !strings.Contains(body, test.text) || !strings.Contains(body, `value="geometry"`) {
				t.Errorf("%s/%s: %d %s", name, mode, response.StatusCode, body)
			}
		}
	}
}

func TestDropTable(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	backend.sqlRead = func(sqldb.ReadRequest) (sqldb.Result, error) { return sqldb.Result{}, nil }
	c := newClient(t, backend, web.Options{})
	_, page := c.get("/c/lite/sql/main/users")
	if !strings.Contains(page, "Drop table") || !strings.Contains(page, `hx-delete="/c/lite/sql/main/users"`) {
		t.Fatalf("no drop button:\n%s", page)
	}
	headers := hxHeaders(t, c)
	response, _ := c.do(http.MethodDelete, "/c/lite/sql/main/users", headers, nil)
	if response.Header.Get("HX-Redirect") != "/c/lite/" || len(writes) != 1 || writes[0] != "sqldrop:main.users" {
		t.Fatalf("redirect %q writes %q", response.Header.Get("HX-Redirect"), writes)
	}
	for _, opts := range []web.Options{{ReadOnly: true}, {NoDelete: true}} {
		c = newClient(t, backend, opts)
		_, page = c.get("/c/lite/sql/main/users")
		if strings.Contains(page, "Drop table") {
			t.Errorf("%+v shows the drop button", opts)
		}
		writes = nil
		c.do(http.MethodDelete, "/c/lite/sql/main/users", hxHeaders(t, c), nil)
		if len(writes) != 0 {
			t.Errorf("%+v dropped: %q", opts, writes)
		}
	}
}

func TestDatabasesPage(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	backend.sqlDatabases = []sqldb.DatabaseInfo{{Name: "main_db", Owner: "me", Size: 8192, Current: true}, {Name: "other", Owner: "me", Size: 2 << 20}, {Name: "locked", Owner: "x", Size: -1}}
	c := newClient(t, backend, web.Options{})
	_, body := c.get("/c/lite/databases")
	for _, want := range []string{"main_db", "this connection", "2 MiB", "–", `hx-delete="/c/lite/databases/other"`, `hx-post="/c/lite/databases/other/connect"`, "hx-prompt=", "Create database"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `hx-delete="/c/lite/databases/main_db"`) {
		t.Error("the current database can be dropped")
	}
	headers := hxHeaders(t, c)
	c.do(http.MethodPost, "/c/lite/databases", headers, url.Values{"name": {" fresh "}})
	// Dropping needs the typed name.
	response, body := c.do(http.MethodDelete, "/c/lite/databases/other", headers, nil)
	expectStatus(t, response, http.StatusBadRequest)
	if !strings.Contains(body, "does not match") {
		t.Errorf("body %s", body)
	}
	wrong := headers.Clone()
	wrong.Set("HX-Prompt", "OTHER")
	response, _ = c.do(http.MethodDelete, "/c/lite/databases/other", wrong, nil)
	expectStatus(t, response, http.StatusBadRequest)
	right := headers.Clone()
	right.Set("HX-Prompt", "other")
	c.do(http.MethodDelete, "/c/lite/databases/other", right, nil)
	c.do(http.MethodPost, "/c/lite/databases/other/connect", headers, nil)
	if got := strings.Join(writes, ","); got != "sqlcreatedb:fresh,sqldropdb:other,derive:lite:other" {
		t.Errorf("writes = %s", got)
	}
}

func TestDatabasesPageUnsupportedKindIs404(t *testing.T) {
	backend := sqlBackend()
	backend.err = sqldb.ErrUnsupported
	c := newClient(t, backend, web.Options{})
	response, _ := c.get("/c/lite/databases")
	expectStatus(t, response, http.StatusNotFound)
}

func TestSQLiteCreateAndDeleteFile(t *testing.T) {
	var writes []string
	backend := fakeBackend{writes: &writes, connections: []config.Connection{{ID: "lite", Name: "lite", Kind: config.KindSQLite, URI: "a.db"}}}
	c := newClient(t, backend, web.Options{})
	headers := hxHeaders(t, c)
	c.do(http.MethodPost, "/connections", headers, url.Values{"kind": {"sqlite"}, "name": {"n"}, "uri": {"new.db"}, "create": {"on"}})
	c.do(http.MethodPost, "/connections", headers, url.Values{"kind": {"sqlite"}, "name": {"m"}, "uri": {"old.db"}})
	c.do(http.MethodDelete, "/c/lite/file", headers, nil)
	if got := strings.Join(writes, ","); got != "createsqlite:new.db,addconn:m:old.db:false:false,deletesqlite:lite" {
		t.Errorf("writes = %s", got)
	}
	_, index := c.get("/")
	if !strings.Contains(index, `hx-delete="/c/lite/file"`) || !strings.Contains(index, "Delete file") || !strings.Contains(index, `name="create"`) {
		t.Errorf("index lacks the file controls:\n%s", index)
	}
}
