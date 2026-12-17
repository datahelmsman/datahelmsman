package web_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestDumpDownloadHeadersAndRequests(t *testing.T) {
	var writes []string
	backend := sqlBackend()
	backend.writes = &writes
	c := newClient(t, backend, web.Options{ReadOnly: true}) // dumping is reading
	response, body := c.get("/c/lite/sql/main/users/dump?mode=data")
	expectStatus(t, response, 200)
	if body != "-- dump\n" {
		t.Fatalf("body = %q", body)
	}
	disposition := response.Header.Get("Content-Disposition")
	if !strings.HasPrefix(disposition, `attachment; filename="datahelmsman-lite-main.users-data-`) || !strings.HasSuffix(disposition, `.sql"`) {
		t.Errorf("disposition = %q", disposition)
	}
	if response.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/sql") || response.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", response.Header)
	}
	c.get("/c/lite/dump")
	c.get("/c/lite/dump?mode=schema&schema=main")
	want := []string{
		"sqldump:{Schema:main Table:users SchemaOnly:false DataOnly:true Name:lite}",
		"sqldump:{Schema: Table: SchemaOnly:false DataOnly:false Name:lite}",
		"sqldump:{Schema:main Table: SchemaOnly:true DataOnly:false Name:lite}",
	}
	if strings.Join(writes, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(writes, "\n"), strings.Join(want, "\n"))
	}
}

func TestDumpFileNamesAreSanitised(t *testing.T) {
	backend := sqlBackend()
	backend.connections[0].Name = `evil"; name/../x`
	c := newClient(t, backend, web.Options{})
	_, _ = c.get("/c/lite/dump")
	response, _ := c.get("/c/lite/dump")
	if disposition := response.Header.Get("Content-Disposition"); strings.ContainsAny(strings.TrimPrefix(disposition, "attachment; filename="), `;/\`) && strings.Count(disposition, `"`) != 2 {
		t.Errorf("disposition = %q", disposition)
	}
}

func TestDumpErrorsBeforeAndAfterOutput(t *testing.T) {
	backend := sqlBackend()
	backend.err = sqldb.ErrNotFound
	backend.dump = func(io.Writer) error { return sqldb.ErrNotFound }
	c := newClient(t, backend, web.Options{})
	response, _ := c.get("/c/lite/sql/main/nope/dump")
	expectStatus(t, response, 404)
	if response.Header.Get("Content-Disposition") != "" {
		t.Error("error response has download headers")
	}

	backend = sqlBackend()
	backend.dump = func(w io.Writer) error {
		_, _ = io.WriteString(w, "-- partial\n")
		return errors.New("connection reset by 10.0.0.5")
	}
	c = newClient(t, backend, web.Options{})
	response, body := c.get("/c/lite/dump")
	expectStatus(t, response, 200)
	if !strings.Contains(body, "-- partial") || !strings.Contains(body, "-- ERROR: the dump was aborted") || strings.Contains(body, "10.0.0.5") {
		t.Errorf("body = %q", body)
	}
}

func TestDumpLinksAreOffered(t *testing.T) {
	backend := sqlBackend()
	backend.sqlRead = func(sqldb.ReadRequest) (sqldb.Result, error) { return sqldb.Result{}, nil }
	c := newClient(t, backend, web.Options{ReadOnly: true})
	_, body := c.get("/c/lite/sql/main/users")
	for _, want := range []string{`href="/c/lite/sql/main/users/dump"`, `href="/c/lite/sql/main/users/dump?mode=schema"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	_, tree := c.get("/c/lite/tree")
	for _, want := range []string{`href="/c/lite/dump"`, "Dump database"} {
		if !strings.Contains(tree, want) {
			t.Errorf("explorer lacks %q", want)
		}
	}
}
