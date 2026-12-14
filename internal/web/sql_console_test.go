package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func consoleBackend(writes *[]string, console func(sqldb.ConsoleRequest) (sqldb.ConsoleResult, error)) fakeBackend {
	backend := sqlBackend()
	backend.writes = writes
	backend.console = console
	return backend
}

func TestConsolePageHasFormAndIsLinkedFromTheExplorer(t *testing.T) {
	c := newClient(t, consoleBackend(nil, nil), web.Options{})
	_, home := c.get("/c/lite/tree")
	if !strings.Contains(home, `href="/c/lite/console"`) {
		t.Fatalf("explorer has no console link:\n%s", home)
	}
	response, body := c.get("/c/lite/console?panel=1")
	expectStatus(t, response, 200)
	for _, want := range []string{`name="sql"`, `value="run"`, `value="check"`, "console-result", "Ctrl+Enter"} {
		if !strings.Contains(body, want) {
			t.Errorf("console lacks %q", want)
		}
	}
	if strings.Contains(body, "ide-shell") {
		t.Errorf("the panel content is a fragment")
	}
	// Opened directly, the page asks the client to show the panel.
	_, page := c.get("/c/lite/console")
	if !strings.Contains(page, "ide-shell") || !strings.Contains(page, `data-panel-open="true"`) || strings.Contains(page, `name="sql"`) {
		t.Errorf("console page = %s", page)
	}
}

func TestConsoleShowsResultsAndEscapesThem(t *testing.T) {
	var writes []string
	c := newClient(t, consoleBackend(&writes, func(sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) {
		return sqldb.ConsoleResult{Results: []sqldb.StatementResult{
			{Text: "SELECT '<b>'", Kind: "select", HasRows: true, Columns: []sqldb.Column{{Name: "x", Type: "TEXT"}}, Rows: [][]sqldb.Cell{cells("<b>")}, Elapsed: 1500 * time.Microsecond},
			{Text: "UPDATE t SET a = 1", Kind: "update", Affected: 3},
			{Text: "SELEC", Kind: "other", Affected: -1, Err: `syntax error at "SELEC"`},
		}}, nil
	}), web.Options{})
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"SELECT '<b>'"}, "mode": {"run"}})
	expectStatus(t, response, 200)
	for _, want := range []string{"&lt;b&gt;", "1 row · ", "3 rows affected", `role="alert"`, `syntax error at "SELEC"`} {
		if !strings.Contains(body, want) {
			t.Errorf("result lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<b>") {
		t.Error("cell not escaped")
	}
	if len(writes) != 1 || !strings.Contains(writes[0], "confirmed=false:check=false:ro=false") {
		t.Fatalf("request: %q", writes)
	}
}

func TestConsoleConfirmationFlow(t *testing.T) {
	var writes []string
	c := newClient(t, consoleBackend(&writes, func(request sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) {
		if !request.Confirmed {
			return sqldb.ConsoleResult{Warnings: []string{"DELETE without WHERE removes every row"}}, sqldb.ErrNeedsConfirmation
		}
		return sqldb.ConsoleResult{Results: []sqldb.StatementResult{{Text: request.SQL, Kind: "delete", Affected: 5}}}, nil
	}), web.Options{})
	headers := hxHeaders(t, c)
	_, body := c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"DELETE FROM t"}, "mode": {"run"}})
	for _, want := range []string{"dangerous statements", "DELETE without WHERE", "Run anyway", "confirmed", "#sql-text"} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation lacks %q:\n%s", want, body)
		}
	}
	_, body = c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"DELETE FROM t"}, "mode": {"run"}, "confirmed": {"1"}})
	if !strings.Contains(body, "5 rows affected") {
		t.Fatalf("confirmed run: %s", body)
	}
}

func TestConsoleModesAreForwarded(t *testing.T) {
	var writes []string
	c := newClient(t, consoleBackend(&writes, nil), web.Options{ReadOnly: true, NoDelete: true})
	headers := hxHeaders(t, c)
	c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"SELECT 1"}, "mode": {"check"}})
	if len(writes) != 1 || !strings.Contains(writes[0], "check=true:ro=true:nodelete=true") {
		t.Fatalf("request: %q", writes)
	}
}

func TestConsoleShowsRefusals(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("%w: statement 1 is a delete statement, but this connection is read-only", sqldb.ErrForbidden),
		fmt.Errorf("%w: unterminated string", sqldb.ErrBadSQL),
	} {
		c := newClient(t, consoleBackend(nil, func(sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) { return sqldb.ConsoleResult{}, err }), web.Options{})
		headers := hxHeaders(t, c)
		response, body := c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"x"}})
		if response.StatusCode != 200 || !strings.Contains(body, `role="alert"`) || !strings.Contains(body, strings.SplitN(err.Error(), ":", 2)[0]) {
			t.Errorf("%v: %d %s", err, response.StatusCode, body)
		}
	}
}

func TestConsoleRequiresCSRFAndHidesDriverErrors(t *testing.T) {
	c := newClient(t, consoleBackend(nil, func(sqldb.ConsoleRequest) (sqldb.ConsoleResult, error) {
		return sqldb.ConsoleResult{}, errString("dial tcp 10.0.0.5:5432: refused")
	}), web.Options{})
	response, _ := c.do(http.MethodPost, "/c/lite/console", nil, url.Values{"sql": {"SELECT 1"}})
	expectStatus(t, response, http.StatusForbidden)
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPost, "/c/lite/console", headers, url.Values{"sql": {"SELECT 1"}})
	if response.StatusCode != http.StatusBadGateway || strings.Contains(body, "10.0.0.5") {
		t.Fatalf("%d %s", response.StatusCode, body)
	}
}
