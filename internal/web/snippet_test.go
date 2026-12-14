package web_test

import (
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestMongoSnippetPage(t *testing.T) {
	var writes []string
	backend := fakeBackend{connections: []config.Connection{{ID: "dev", Name: "dev", URI: "mongodb://h"}}, writes: &writes}
	c := newClient(t, backend, web.Options{ReadOnly: true}) // showing code is reading
	response, body := c.get("/c/dev/db/app/people/snippet?query=%7Ba%3A1%7D&order=%7Bn%3A-1%7D&lang=python")
	expectStatus(t, response, 200)
	for _, want := range []string{"Code for people", "json_util.loads", "MONGODB_URI", `class="sql-tab active"`, "lang=go", "lang=typescript"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if len(writes) != 1 || writes[0] != "queryjson:{a:1}|{n:-1}" {
		t.Errorf("requests = %v", writes)
	}
	// An unknown language falls back to Go instead of failing.
	_, body = c.get("/c/dev/db/app/people/snippet?lang=cobol")
	if !strings.Contains(body, "mongo.Connect") {
		t.Errorf("fallback is not Go:\n%s", body)
	}
}

func TestCollectionPageLinksToItsSnippet(t *testing.T) {
	backend := fakeBackend{connections: []config.Connection{{ID: "dev", Name: "dev", URI: "mongodb://h"}}}
	c := newClient(t, backend, web.Options{})
	_, body := c.get("/c/dev/db/app/people?query=%7Ba%3A1%7D")
	if !strings.Contains(body, `href="/c/dev/db/app/people/snippet?query=%7Ba%3A1%7D"`) {
		t.Errorf("no snippet link:\n%s", body)
	}
}

func TestSQLSnippetPage(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{ReadOnly: true})
	response, body := c.get("/c/lite/sql/main/users/snippet?lang=java&where=id%3E1&m%5Bname%5D=x")
	expectStatus(t, response, 200)
	for _, want := range []string{"Code for main.users", "DriverManager", "jdbc:sqlite", "sql-workspace"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if len(writes) != 1 || !strings.Contains(writes[0], "Where:id>1") || !strings.Contains(writes[0], "Column:name Value:x") {
		t.Errorf("requests = %v", writes)
	}
	_, table := c.get("/c/lite/sql/main/users")
	if !strings.Contains(table, `href="/c/lite/sql/main/users/snippet`) {
		t.Errorf("table page has no snippet link:\n%s", table)
	}
}
