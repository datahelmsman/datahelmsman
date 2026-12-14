package web_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestMongoPagesLiveInTheSharedShell(t *testing.T) {
	c := newClient(t, fakeBackend{databases: []string{"app"}, collections: []string{"things"}, connections: []config.Connection{{Name: "dev", URI: "mongodb://x"}}}, web.Options{})
	response, body := c.get("/c/dev/db/app")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"ide-shell", `id="explorer"`, `id="content"`, `hx-get="/c/dev/tree"`, "dev · mongo"} {
		if !strings.Contains(body, want) {
			t.Errorf("full page lacks %q", want)
		}
	}
	// A swap into #content gets the content, a title and the status bar only.
	response, fragment := c.do(http.MethodGet, "/c/dev/db/app", http.Header{"Hx-Request": {"true"}, "Hx-Target": {"content"}}, nil)
	expectStatus(t, response, http.StatusOK)
	if strings.Contains(fragment, "<html") || strings.Contains(fragment, "ide-shell") ||
		!strings.Contains(fragment, "Viewing Database: app") || !strings.Contains(fragment, `id="status-conn"`) || !strings.Contains(fragment, "<title>") {
		t.Errorf("fragment = %s", fragment)
	}
}

func TestExplorerListsDatabasesAndCollectionsOfAMongoConnection(t *testing.T) {
	c := newClient(t, fakeBackend{databases: []string{"app", "x y"}, collections: []string{"things"}}, web.Options{})
	response, tree := c.get("/c/dev/tree")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{`hx-get="/c/dev/mongotree/app"`, `hx-get="/c/dev/mongotree/x%20y"`} {
		if !strings.Contains(tree, want) {
			t.Errorf("tree lacks %q:\n%s", want, tree)
		}
	}
	response, collections := c.get("/c/dev/mongotree/app")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(collections, `href="/c/dev/db/app/things"`) || strings.Contains(collections, "<html") {
		t.Errorf("collections = %s", collections)
	}
}

func TestResultsFragmentIsOnlyForTheResultsTarget(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{})
	_, results := c.do(http.MethodGet, "/c/dev/db/app/things", http.Header{"Hx-Request": {"true"}, "Hx-Target": {"results"}}, nil)
	_, page := c.do(http.MethodGet, "/c/dev/db/app/things", http.Header{"Hx-Request": {"true"}, "Hx-Target": {"content"}}, nil)
	if strings.Contains(results, "Pipeline designer") || !strings.Contains(page, "Pipeline designer") {
		t.Errorf("results = %q\npage = %q", results, page)
	}
}

func TestOnlyTablesCollectionsAndToolsAreTabs(t *testing.T) {
	backend := sqlBackend()
	c := newClient(t, backend, web.Options{})
	_, table := c.get("/c/lite/sql/main/users?page=2")
	for _, want := range []string{`id="ctx"`, `data-conn="lite"`, `data-tab-key="/c/lite/sql/main/users"`, `data-tab-url="/c/lite/sql/main/users?page=2"`, `data-tab-title="users"`, `data-tab-icon="table"`, `id="item-tabs"`} {
		if !strings.Contains(table, want) {
			t.Errorf("table page lacks %q", want)
		}
	}
	for _, path := range []string{"/c/lite/sql/main/users/new", "/c/lite/search?q=x", "/c/lite/diff", "/c/lite/new-table"} {
		_, body := c.get(path)
		if strings.Contains(body, "data-tab-key") {
			t.Errorf("%s must not be a tab", path)
		}
		if path != "/c/lite/sql/main/users/new" && !strings.Contains(body, `data-conn="lite"`) {
			t.Errorf("%s lacks the connection", path)
		}
	}
	_, console := c.get("/c/lite/console")
	if !strings.Contains(console, `data-tab-icon="console"`) {
		t.Errorf("console is a tab")
	}
	_, fragment := c.do(http.MethodGet, "/c/lite/sql/main/users", http.Header{"Hx-Request": {"true"}, "Hx-Target": {"content"}}, nil)
	if !strings.Contains(fragment, `data-tab-key="/c/lite/sql/main/users"`) || strings.Contains(fragment, `id="conn-tabs"`) {
		t.Errorf("a swap carries the tab data but not the bars: %s", fragment)
	}
}
