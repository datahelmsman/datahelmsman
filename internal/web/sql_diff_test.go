package web_test

import (
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestSQLDiffShowsTheFormAndComparesAgainstItself(t *testing.T) {
	backend := sqlBackend()
	backend.graph = sqldb.SchemaGraph{Tables: []sqldb.TableInfo{{Table: sqldb.Table{Name: "users"}, Columns: []sqldb.Column{{Name: "id", Type: "integer"}}}}}
	c := newClient(t, backend, web.Options{})

	response, body := c.get("/c/lite/diff")
	if response.StatusCode != 200 || !strings.Contains(body, "Compare schemas") || !strings.Contains(body, `name="to"`) {
		t.Fatalf("form: %d %s", response.StatusCode, body)
	}
	response, body = c.get("/c/lite/diff?schema=main&to=lite&to_schema=main")
	if response.StatusCode != 200 || !strings.Contains(body, "No differences.") {
		t.Errorf("same schema: %d %s", response.StatusCode, body)
	}
	response, _ = c.get("/c/lite/diff?schema=main&to=nope&to_schema=main")
	if response.StatusCode != 404 {
		t.Errorf("unknown target: %d", response.StatusCode)
	}
}
