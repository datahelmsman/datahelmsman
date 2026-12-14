package web_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func sqlBackend() fakeBackend {
	return fakeBackend{
		connections: []config.Connection{{ID: "lite", Name: "lite", Kind: config.KindSQLite, URI: "a.db"}},
		sqlTables:   []sqldb.Table{{Schema: "main", Name: "users"}, {Schema: "main", Name: "user_names", View: true}},
	}
}

func TestSQLConnectionOpensTableWorkspace(t *testing.T) {
	c := newClient(t, sqlBackend(), web.Options{})
	response, body := c.get("/c/lite/")
	expectStatus(t, response, 200)
	for _, want := range []string{"ide-shell", `id="explorer"`, "/c/lite/tree", "lite · sqlite"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	// Documents and tables never share a page.
	if strings.Contains(body, "Create database") || strings.Contains(body, "collection") {
		t.Errorf("document UI leaked into the SQL page:\n%s", body)
	}
}

func TestSQLTreeListsTablesAndViews(t *testing.T) {
	c := newClient(t, sqlBackend(), web.Options{})
	response, body := c.get("/c/lite/sqltree/main")
	expectStatus(t, response, 200)
	if !strings.Contains(body, "users") || !strings.Contains(body, "user_names") || !strings.Contains(body, "(view)") {
		t.Fatalf("tree: %s", body)
	}
}

func TestSQLWrongKindIsNotFound(t *testing.T) {
	backend := sqlBackend()
	backend.err = service.ErrWrongKind
	c := newClient(t, backend, web.Options{})
	response, _ := c.get("/c/lite/sql/main/users")
	expectStatus(t, response, 404)
	response, _ = c.get("/c/lite/db/x")
	expectStatus(t, response, 404)
}

func TestSQLFailureHidesDriverDetails(t *testing.T) {
	backend := sqlBackend()
	backend.err = errString("dial tcp 10.0.0.5:5432: refused")
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/lite/sql/main/users")
	expectStatus(t, response, 502)
	if strings.Contains(body, "10.0.0.5") {
		t.Fatalf("leaked: %s", body)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func gridBackend(read func(sqldb.ReadRequest) (sqldb.Result, error)) fakeBackend {
	backend := sqlBackend()
	backend.sqlRead = read
	return backend
}

func cells(values ...string) []sqldb.Cell {
	out := make([]sqldb.Cell, len(values))
	for i, v := range values {
		out[i] = sqldb.Cell{Text: v}
	}
	return out
}

func TestSQLTableShowsGridWithPaging(t *testing.T) {
	var got sqldb.ReadRequest
	c := newClient(t, gridBackend(func(request sqldb.ReadRequest) (sqldb.Result, error) {
		got = request
		return sqldb.Result{
			Columns: []sqldb.Column{{Name: "id", Type: "integer", PK: 1}, {Name: "name", Type: "text"}},
			Rows:    [][]sqldb.Cell{cells("51", "<b>x</b>"), {{Text: "52"}, {Text: "NULL", Null: true}}},
			Total:   120,
		}, nil
	}), web.Options{})
	response, body := c.get("/c/lite/sql/main/users?page=2&where=id%3E3&sort=name&dir=desc")
	expectStatus(t, response, 200)
	if got.Where != "id>3" || got.Offset != 50 || got.Limit != 50 || len(got.Sort) != 1 || got.Sort[0].Column != "name" || !got.Sort[0].Desc {
		t.Fatalf("request: %+v", got)
	}
	for _, want := range []string{"51–52 of 120", "Previous", "Next", "&lt;b&gt;x&lt;/b&gt;", "sql-null", "main.users", `value="id&gt;3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<b>x</b>") {
		t.Error("cell value was not escaped")
	}
	// Clicking the sorted column flips the direction and resets the page.
	if !strings.Contains(body, `users?sort=name&amp;where=id%3E3"`) {
		t.Errorf("sort links:\n%s", body)
	}
}

func TestSQLTableFragmentOmitsWorkspace(t *testing.T) {
	c := newClient(t, gridBackend(func(sqldb.ReadRequest) (sqldb.Result, error) { return sqldb.Result{}, nil }), web.Options{})
	_, full := c.get("/c/lite/sql/main/users")
	if !strings.Contains(full, "ide-shell") || !strings.Contains(full, "<html") {
		t.Fatalf("full page: %s", full)
	}
	response, fragment := c.do("GET", "/c/lite/sql/main/users", map[string][]string{"HX-Request": {"true"}}, nil)
	expectStatus(t, response, 200)
	if strings.Contains(fragment, "ide-shell") || strings.Contains(fragment, "<html") || !strings.Contains(fragment, "no rows") {
		t.Fatalf("fragment: %s", fragment)
	}
	// History restores need the whole page.
	_, restored := c.do("GET", "/c/lite/sql/main/users", map[string][]string{"HX-Request": {"true"}, "HX-History-Restore-Request": {"true"}}, nil)
	if !strings.Contains(restored, "<html") {
		t.Fatalf("history restore got a fragment")
	}
}

func TestSQLTableShowsFilterError(t *testing.T) {
	c := newClient(t, gridBackend(func(sqldb.ReadRequest) (sqldb.Result, error) {
		return sqldb.Result{Columns: []sqldb.Column{{Name: "id", Type: "integer"}}}, fmt.Errorf("%w: where: not allowed in a filter: ;", sqldb.ErrBadFilter)
	}), web.Options{})
	response, body := c.get("/c/lite/sql/main/users?where=1%3D1%3B")
	expectStatus(t, response, 200)
	if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "not allowed in a filter") || !strings.Contains(body, `value="1=1;"`) {
		t.Fatalf("body: %s", body)
	}
}

func TestSQLTableUnknownIs404(t *testing.T) {
	backend := sqlBackend()
	backend.err = fmt.Errorf("%w: table", sqldb.ErrNotFound)
	c := newClient(t, backend, web.Options{})
	response, _ := c.get("/c/lite/sql/main/nope")
	expectStatus(t, response, 404)
}

func TestSQLStructureAndDDLTabs(t *testing.T) {
	backend := sqlBackend()
	def := "now()"
	backend.sqlInfo = sqldb.TableInfo{
		Table:       sqldb.Table{Schema: "main", Name: "users"},
		Columns:     []sqldb.Column{{Name: "id", Type: "integer", PK: 1}, {Name: "at", Type: "timestamptz", Nullable: true, Default: &def}},
		Indexes:     []sqldb.Index{{Name: "users_pkey", Unique: true, Definition: "(id)"}},
		ForeignKeys: []sqldb.ForeignKey{{Name: "fk", Definition: "(x) → y(z)"}},
		DDL:         "CREATE TABLE users (id integer); -- <script>",
	}
	c := newClient(t, backend, web.Options{})
	_, body := c.get("/c/lite/sql/main/users?tab=structure")
	for _, want := range []string{"Columns", "timestamptz", "now()", "users_pkey", "unique", "Foreign keys", "(x) → y(z)"} {
		if !strings.Contains(body, want) {
			t.Errorf("structure lacks %q", want)
		}
	}
	_, body = c.get("/c/lite/sql/main/users?tab=ddl")
	if !strings.Contains(body, "CREATE TABLE users") || strings.Contains(body, "<script>") {
		t.Errorf("ddl: %s", body)
	}
}

func fkBackend() fakeBackend {
	backend := sqlBackend()
	backend.sqlRead = func(sqldb.ReadRequest) (sqldb.Result, error) {
		return sqldb.Result{
			Columns: []sqldb.Column{{Name: "id", PK: 1}, {Name: "user_id"}, {Name: "note"}},
			Rows: [][]sqldb.Cell{
				{{Text: "1"}, {Text: "7"}, {Text: "x"}},
				{{Text: "2"}, {Null: true, Text: "NULL"}, {Text: "y"}},
				{{Text: "3"}, {Text: "a&b=c d"}, {Text: "z"}},
			},
			Total:       3,
			ForeignKeys: []sqldb.ForeignKey{{Name: "fk", Columns: []string{"user_id"}, RefSchema: "main", RefTable: "users", RefColumns: []string{"id"}}},
		}, nil
	}
	return backend
}

func TestForeignKeyValuesLinkToTheReferencedRows(t *testing.T) {
	c := newClient(t, fkBackend(), web.Options{})
	response, body := c.get("/c/lite/sql/main/posts")
	expectStatus(t, response, 200)
	if !strings.Contains(body, `href="/c/lite/sql/main/users?m%5Bid%5D=7"`) {
		t.Errorf("no link for 7:\n%s", body)
	}
	if !strings.Contains(body, "m%5Bid%5D=a%26b%3Dc+d") {
		t.Errorf("value not escaped:\n%s", body)
	}
	if strings.Count(body, `href="/c/lite/sql/main/users?`) != 2 { // NULL has no link
		t.Errorf("link count wrong:\n%s", body)
	}
}

func TestMatchParametersFilterAndAppearAsChips(t *testing.T) {
	var got sqldb.ReadRequest
	backend := fkBackend()
	inner := backend.sqlRead
	backend.sqlRead = func(request sqldb.ReadRequest) (sqldb.Result, error) {
		got = request
		return inner(request)
	}
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/lite/sql/main/posts?m%5Bid%5D=7")
	expectStatus(t, response, 200)
	if len(got.Match) != 1 || got.Match[0].Column != "id" || got.Match[0].Value != "7" {
		t.Errorf("request match = %+v", got.Match)
	}
	for _, want := range []string{"Filtered by:", "id = 7", `name="m[id]"`, `value="7"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if !strings.Contains(body, `href="/c/lite/sql/main/posts"`) { // the ✕ link clears the condition
		t.Errorf("no clear link:\n%s", body)
	}
}

func TestStructureTabLinksRelations(t *testing.T) {
	backend := sqlBackend()
	backend.sqlInfo = sqldb.TableInfo{
		Table:       sqldb.Table{Schema: "main", Name: "posts"},
		Columns:     []sqldb.Column{{Name: "id"}},
		ForeignKeys: []sqldb.ForeignKey{{Name: "fk", Definition: "(user_id) → users(id)", Columns: []string{"user_id"}, RefSchema: "main", RefTable: "users", RefColumns: []string{"id"}}},
	}
	backend.references = []sqldb.Reference{{Schema: "main", Table: "comments", Key: sqldb.ForeignKey{Name: "fk_c", Definition: "(post_id) → posts(id)"}}}
	c := newClient(t, backend, web.Options{})
	_, body := c.get("/c/lite/sql/main/posts?tab=structure")
	for _, want := range []string{`href="/c/lite/sql/main/users"`, "Referenced by", `href="/c/lite/sql/main/comments"`} {
		if !strings.Contains(body, want) {
			t.Errorf("structure lacks %q:\n%s", want, body)
		}
	}
}

func TestExplorerTreeListsSchemasOfASQLConnection(t *testing.T) {
	c := newClient(t, sqlBackend(), web.Options{})
	response, body := c.get("/c/lite/tree")
	expectStatus(t, response, 200)
	for _, want := range []string{"/c/lite/sqltree/main", `href="/c/lite/console"`, `type="search"`} {
		if !strings.Contains(body, want) {
			t.Errorf("tree lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<html") {
		t.Errorf("tree is a fragment:\n%s", body)
	}
}
