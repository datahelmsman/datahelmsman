package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func scriptBackend() fakeBackend {
	backend := consoleBackend(nil, func(sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) {
		return sqldb.ConsoleResult{Results: []sqldb.StatementResult{{Text: "SELECT 1", Kind: "select", Affected: -1}}}, nil
	})
	backend.scripts = &scriptBook{}
	return backend
}

func TestConsoleRunsLandInTheHistoryAndRefreshTheLibrary(t *testing.T) {
	backend := scriptBackend()
	c := newClient(t, backend, web.Options{})
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"SELECT 1"}, "mode": {"run"}})
	expectStatus(t, response, 200)
	if len(backend.scripts.history) != 1 || backend.scripts.history[0].SQL != "SELECT 1" {
		t.Fatalf("history = %+v", backend.scripts.history)
	}
	if !strings.Contains(body, `id="console-library"`) || !strings.Contains(body, `hx-swap-oob="true"`) || !strings.Contains(body, "?panel=1&amp;script=h0") {
		t.Errorf("library not refreshed out of band:\n%s", body)
	}
	// Checking the syntax is not a run.
	c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"SELECT 2"}, "mode": {"check"}})
	if len(backend.scripts.history) != 1 {
		t.Errorf("a syntax check was recorded: %+v", backend.scripts.history)
	}
}

func TestConsolePageShowsLibraryAndLoadsScripts(t *testing.T) {
	backend := scriptBackend()
	backend.scripts.saved = append(backend.scripts.saved, scriptView("s0", "Monthly <report>", "SELECT\n  *\nFROM t"))
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/lite/console?panel=1")
	expectStatus(t, response, 200)
	for _, want := range []string{"Saved scripts", "Monthly &lt;report&gt;", "?panel=1&amp;script=s0", "Save script", "History"} {
		if !strings.Contains(body, want) {
			t.Errorf("console lacks %q", want)
		}
	}
	_, loaded := c.get("/c/lite/console?panel=1&script=s0")
	if !strings.Contains(loaded, "SELECT\n  *\nFROM t") {
		t.Errorf("script not loaded into the box:\n%s", loaded)
	}
	// An unknown id just shows an empty console.
	if response, _ := c.get("/c/lite/console?panel=1&script=nope"); response.StatusCode != 200 {
		t.Errorf("unknown script: %d", response.StatusCode)
	}
}

func TestSaveAndDeleteScripts(t *testing.T) {
	backend := scriptBackend()
	c := newClient(t, backend, web.Options{ReadOnly: true}) // scripts are the user's own data, not the database
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPost, "/c/lite/console/scripts", headers, url.Values{"script_name": {"mine"}, "sql": {"SELECT 7"}})
	expectStatus(t, response, 200)
	if len(backend.scripts.saved) != 1 || !strings.Contains(body, "mine") {
		t.Fatalf("saved = %+v\n%s", backend.scripts.saved, body)
	}
	_, body = c.do(http.MethodPost, "/c/lite/console/scripts", headers, url.Values{"script_name": {""}, "sql": {"SELECT 7"}})
	if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "give the script a name") {
		t.Errorf("refusal not shown:\n%s", body)
	}
	response, _ = c.do(http.MethodDelete, "/c/lite/console/scripts/s0", headers, nil)
	expectStatus(t, response, 200)
	if len(backend.scripts.saved) != 0 {
		t.Errorf("not deleted: %+v", backend.scripts.saved)
	}
	backend.scripts.history = append(backend.scripts.history, scriptView("h9", "", "SELECT 9"))
	c.do(http.MethodDelete, "/c/lite/console/history", headers, nil)
	if len(backend.scripts.history) != 0 {
		t.Errorf("history not cleared: %+v", backend.scripts.history)
	}
}

func TestConsoleWithoutScriptStoreHasNoLibrary(t *testing.T) {
	c := newClient(t, consoleBackend(nil, nil), web.Options{})
	_, body := c.get("/c/lite/console")
	if strings.Contains(body, "console-library") {
		t.Errorf("library shown without a store:\n%s", body)
	}
}

func TestConsoleWordsAndCompletionHooks(t *testing.T) {
	c := newClient(t, consoleBackend(nil, nil), web.Options{ReadOnly: true})
	response, body := c.get("/c/lite/console/words")
	expectStatus(t, response, 200)
	if response.Header.Get("Content-Type") != "application/json" || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", response.Header)
	}
	if !strings.Contains(body, `"tables":["users"]`) || !strings.Contains(body, `"users":["id","name"]`) {
		t.Errorf("words = %s", body)
	}
	_, page := c.get("/c/lite/console?panel=1")
	for _, want := range []string{`data-words-url="/c/lite/console/words"`} {
		if !strings.Contains(page, want) {
			t.Errorf("console lacks %q", want)
		}
	}
}
