package web_test

import (
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func diagramBackend() fakeBackend {
	backend := sqlBackend()
	backend.graph = sqldb.SchemaGraph{Tables: []sqldb.TableInfo{
		{Table: sqldb.Table{Schema: "main", Name: "users"}, Columns: []sqldb.Column{{Name: "id", Type: "integer", PK: 1}}},
		{
			Table:   sqldb.Table{Schema: "main", Name: "posts"},
			Columns: []sqldb.Column{{Name: "id", Type: "integer", PK: 1}, {Name: "user_id", Type: "integer"}},
			ForeignKeys: []sqldb.ForeignKey{
				{Name: "fk_user", Columns: []string{"user_id"}, RefSchema: "main", RefTable: "users", RefColumns: []string{"id"}},
				{Name: "fk_other", Columns: []string{"user_id"}, RefSchema: "elsewhere", RefTable: "x", RefColumns: []string{"id"}},
			},
		},
		{Table: sqldb.Table{Schema: "main", Name: `<img src=x onerror=alert(1)>`}, Columns: []sqldb.Column{{Name: "a", Type: "text"}}},
	}}
	return backend
}

func TestDiagramPageDrawsTablesAndRelations(t *testing.T) {
	var writes []string
	backend := diagramBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{ReadOnly: true}) // looking is reading
	response, body := c.get("/c/lite/erd/main")
	expectStatus(t, response, 200)
	for _, want := range []string{"Diagram of main", "3 tables, 1 relations", `<svg class="erd"`, `href="/c/lite/sql/main/posts"`, "posts(user_id) → users(id)", "1 foreign keys point into other schemas", "format=svg"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "<img src=x") {
		t.Errorf("a table name was not escaped:\n%s", body)
	}
	if len(writes) != 1 || writes[0] != "sqlgraph:main" {
		t.Errorf("requests = %v", writes)
	}
}

func TestDiagramFocusAndDownloads(t *testing.T) {
	c := newClient(t, diagramBackend(), web.Options{})
	_, body := c.get("/c/lite/erd/main?table=users")
	if !strings.Contains(body, "2 tables, 1 relations") || !strings.Contains(body, "Show the whole schema") {
		t.Errorf("focus view wrong:\n%s", body)
	}
	response, svg := c.get("/c/lite/erd/main?format=svg")
	expectStatus(t, response, 200)
	if response.Header.Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(svg, "<?xml") || !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("svg download: %v\n%s", response.Header, svg)
	}
	if !strings.Contains(response.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("svg has no restrictive CSP: %v", response.Header)
	}
	response, text := c.get("/c/lite/erd/main?format=mermaid")
	expectStatus(t, response, 200)
	if !strings.HasPrefix(text, "erDiagram") || !strings.Contains(text, "users ||--o{ posts") {
		t.Errorf("mermaid: %s", text)
	}
}

func TestDiagramLinksAndErrors(t *testing.T) {
	c := newClient(t, diagramBackend(), web.Options{})
	_, tree := c.get("/c/lite/sqltree/main")
	if !strings.Contains(tree, `href="/c/lite/erd/main"`) {
		t.Errorf("tree has no diagram link:\n%s", tree)
	}
	_, table := c.get("/c/lite/sql/main/users")
	if !strings.Contains(table, `/c/lite/erd/main?table=users`) {
		t.Errorf("table page has no focused diagram link:\n%s", table)
	}
	missing := diagramBackend()
	missing.err = sqldb.ErrNotFound
	response, _ := newClient(t, missing, web.Options{}).get("/c/lite/erd/nope")
	expectStatus(t, response, 404)
}
