package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestSQLExportDownloadAndRequest(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{ReadOnly: true}) // exporting is reading
	response, body := c.get("/c/lite/sql/main/users/export?format=csv&where=id%3E1&sort=name&dir=desc")
	expectStatus(t, response, 200)
	if body != "id\n1\n" {
		t.Fatalf("body = %q", body)
	}
	if got := response.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/csv") {
		t.Errorf("content type = %q", got)
	}
	if got := response.Header.Get("Content-Disposition"); !strings.HasSuffix(got, `.csv"`) || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %q / %v", got, response.Header)
	}
	if len(writes) != 1 || !strings.Contains(writes[0], "sqlexport:main.users:csv:") || !strings.Contains(writes[0], "Where:id>1") || !strings.Contains(writes[0], "Desc:true") {
		t.Errorf("requests = %v", writes)
	}
	response, _ = c.get("/c/lite/sql/main/users/export?format=exe")
	expectStatus(t, response, 400)
}

func TestSQLExportErrors(t *testing.T) {
	backend := sqlBackend()
	backend.err = sqldb.ErrNotFound
	c := newClient(t, backend, web.Options{})
	response, _ := c.get("/c/lite/sql/main/nope/export?format=json")
	expectStatus(t, response, 404)
}

func TestConsoleExportPostAndForm(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{ReadOnly: true})
	response, body := c.do(http.MethodPost, "/c/lite/console/export", hxHeaders(t, c), url.Values{"sql": {"SELECT 1"}, "format": {"jsonl"}})
	expectStatus(t, response, 200)
	if body != "a\n1\n" || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Errorf("body = %q, headers = %v", body, response.Header)
	}
	if len(writes) != 1 || writes[0] != "sqlexportquery:jsonl:SELECT 1" {
		t.Errorf("requests = %v", writes)
	}
	response, _ = c.do(http.MethodPost, "/c/lite/console/export", hxHeaders(t, c), url.Values{"sql": {"SELECT 1"}, "format": {"sql"}})
	expectStatus(t, response, 400)
}
