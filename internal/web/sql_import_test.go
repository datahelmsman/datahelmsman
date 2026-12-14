package web_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func uploadCSV(t *testing.T, c *client, path, content string, fields map[string]string) (*http.Response, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if content != "" {
		part, _ := form.CreateFormFile("file", "data.csv")
		_, _ = io.WriteString(part, content)
	}
	for key, value := range fields {
		_ = form.WriteField(key, value)
	}
	_ = form.Close()
	request, err := http.NewRequest(http.MethodPost, c.server.URL+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	for key, values := range hxHeaders(t, c) {
		request.Header[key] = values
	}
	response, err := c.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	text, _ := io.ReadAll(response.Body)
	return response, string(text)
}

func TestSQLImportFormAndUpload(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{})
	_, page := c.get("/c/lite/sql/main/users/import")
	for _, want := range []string{"Import CSV into main.users", `enctype="multipart/form-data"`, `name="file"`, `name="dry_run"`, "semicolon"} {
		if !strings.Contains(page, want) {
			t.Errorf("form lacks %q", want)
		}
	}
	response, body := uploadCSV(t, c, "/c/lite/sql/main/users/import", "name\na\nb\n", map[string]string{"delimiter": "tab", "dry_run": "on"})
	expectStatus(t, response, 200)
	if !strings.Contains(body, "Dry run succeeded: 2 rows") {
		t.Errorf("dry run message: %s", body)
	}
	if len(writes) != 1 || !strings.Contains(writes[0], "Delimiter:9") || !strings.Contains(writes[0], "DryRun:true") || !strings.Contains(writes[0], `"name\na\nb\n"`) {
		t.Errorf("requests = %v", writes)
	}
	_, body = uploadCSV(t, c, "/c/lite/sql/main/users/import", "name\na\n", map[string]string{"delimiter": ";"})
	if !strings.Contains(body, "2 rows imported.") || !strings.Contains(writes[1], "Delimiter:59") {
		t.Errorf("import message: %s / %v", body, writes)
	}
	_, body = uploadCSV(t, c, "/c/lite/sql/main/users/import", "", nil)
	if !strings.Contains(body, "Choose a CSV file") {
		t.Errorf("no file: %s", body)
	}
}

func TestSQLImportIsAWriteAndShowsDataErrors(t *testing.T) {
	var writes []string
	ro := sqlBackend()
	ro.writes = &writes
	c := newClient(t, ro, web.Options{ReadOnly: true})
	response, _ := uploadCSV(t, c, "/c/lite/sql/main/users/import", "name\na\n", nil)
	if response.Header.Get("HX-Redirect") == "" || len(writes) != 0 {
		t.Errorf("read-only mode let the import through: %v %v", response.Header, writes)
	}

	backend := sqlBackend()
	backend.err = sqldb.ErrBadValue
	c = newClient(t, backend, web.Options{})
	response, body := uploadCSV(t, c, "/c/lite/sql/main/users/import", "name\na\n", nil)
	expectStatus(t, response, 200)
	if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "invalid value") {
		t.Errorf("data error not shown: %s", body)
	}
	// The table page offers the import except in read-only mode.
	_, table := newClient(t, sqlBackend(), web.Options{}).get("/c/lite/sql/main/users")
	if !strings.Contains(table, "/c/lite/sql/main/users/import") {
		t.Errorf("no import link:\n%s", table)
	}
	_, table = newClient(t, sqlBackend(), web.Options{ReadOnly: true}).get("/c/lite/sql/main/users")
	if strings.Contains(table, "/users/import") {
		t.Error("read-only mode offers the import")
	}
}
