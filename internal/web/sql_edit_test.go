package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func editableInfo() sqldb.TableInfo {
	dflt := "now()"
	return sqldb.TableInfo{
		Table: sqldb.Table{Schema: "main", Name: "users"},
		Columns: []sqldb.Column{
			{Name: "id", Type: "integer", PK: 1, Extra: "GENERATED ALWAYS AS IDENTITY"},
			{Name: "name", Type: "text", Nullable: true},
			{Name: "seen", Type: "timestamptz", Nullable: true, Default: &dflt},
			{Name: "avatar", Type: "bytea", Nullable: true},
		},
	}
}

func editableRow() sqldb.Row {
	return sqldb.Row{
		Info: editableInfo(), Revision: "rev1",
		Cells: []sqldb.Cell{{Text: "7"}, {Text: "line1\nline2"}, {Null: true, Text: "NULL"}, {Binary: true, Text: "<2 bytes> 0x00ff"}},
	}
}

func editBackend(writes *[]string) fakeBackend {
	backend := sqlBackend()
	backend.sqlInfo = editableInfo()
	backend.sqlRow = editableRow()
	backend.writes = writes
	backend.sqlRead = func(sqldb.ReadRequest) (sqldb.Result, error) {
		return sqldb.Result{
			Columns: editableInfo().Columns,
			Rows:    [][]sqldb.Cell{cells("7", "x", "NULL", "b"), cells("8", "y", "NULL", "b")},
			Keys:    [][]string{{"7"}, nil},
			Total:   2,
		}, nil
	}
	return backend
}

func TestGridOffersEditingOnlyForAddressableRows(t *testing.T) {
	c := newClient(t, editBackend(nil), web.Options{})
	_, body := c.get("/c/lite/sql/main/users")
	if !strings.Contains(body, "+ Row") || strings.Count(body, ">Edit<") != 1 || !strings.Contains(body, "k.id=7") {
		t.Fatalf("grid: %s", body)
	}
	// Without a primary key nothing is editable and the page says why.
	backend := sqlBackend()
	backend.sqlRead = func(sqldb.ReadRequest) (sqldb.Result, error) {
		return sqldb.Result{Columns: []sqldb.Column{{Name: "a", Type: "text"}}, Rows: [][]sqldb.Cell{cells("1")}, Total: 1}, nil
	}
	c = newClient(t, backend, web.Options{})
	_, body = c.get("/c/lite/sql/main/users")
	if strings.Contains(body, "+ Row") || strings.Contains(body, ">Edit<") || !strings.Contains(body, "no primary key") {
		t.Fatalf("no-pk grid: %s", body)
	}
}

func TestReadOnlyModeHidesEditing(t *testing.T) {
	c := newClient(t, editBackend(nil), web.Options{ReadOnly: true})
	_, body := c.get("/c/lite/sql/main/users")
	if strings.Contains(body, "+ Row") || strings.Contains(body, ">Edit<") {
		t.Fatalf("grid: %s", body)
	}
}

func TestInsertFormAndSubmit(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{})
	response, body := c.get("/c/lite/sql/main/users/new?ret=page%3D2")
	expectStatus(t, response, 200)
	for _, want := range []string{`name="f.name"`, `name="n.name"`, `name="d.seen"`, `name="d.id"`, "binary data cannot be entered", `hx-post="/c/lite/sql/main/users/rows"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `name="f.avatar"`) {
		t.Error("binary column got an input")
	}
	headers := hxHeaders(t, c)
	form := url.Values{"f.name": {"Ada"}, "f.id": {""}, "d.id": {"on"}, "f.seen": {"x"}, "n.seen": {"on"}, "ret": {"page=2"}}
	response, _ = c.do(http.MethodPost, "/c/lite/sql/main/users/rows", headers, form)
	expectStatus(t, response, 200)
	if got := response.Header.Get("HX-Redirect"); got != "/c/lite/sql/main/users?page=2" {
		t.Errorf("redirect = %q", got)
	}
	want := "sqlinsert:users:map[id:{ false true} name:{Ada false false} seen:{x true false}]"
	if len(writes) != 1 || writes[0] != want {
		t.Fatalf("writes = %q, want %q", writes, want)
	}
}

func TestEditFormShowsRowAndKeepsKeyReadOnly(t *testing.T) {
	c := newClient(t, editBackend(nil), web.Options{})
	response, body := c.get("/c/lite/sql/main/users/row?k.id=7&ret=where%3Dx")
	expectStatus(t, response, 200)
	for _, want := range []string{"line1\nline2", `name="f.name"`, `<input checked name="n.seen"`, "primary key", `value="rev1"`, "Delete record", "hx-put="} {
		if !strings.Contains(body, want) {
			t.Errorf("edit form lacks %q:\n%s", want, body)
		}
	}
	for _, unwanted := range []string{`name="f.id"`, `name="f.avatar"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("form has %s", unwanted)
		}
	}
}

func TestUpdateSendsOnlyChangedValues(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{})
	headers := hxHeaders(t, c)
	// name unchanged (browser sends CRLF), seen switched from NULL to a value.
	form := url.Values{"f.name": {"line1\r\nline2"}, "f.seen": {"2026-01-01"}, "revision": {"rev1"}, "ret": {"sort=name"}}
	response, _ := c.do(http.MethodPut, "/c/lite/sql/main/users/row?k.id=7&ret=sort%3Dname", headers, form)
	expectStatus(t, response, 200)
	if response.Header.Get("HX-Redirect") != "/c/lite/sql/main/users?sort=name" {
		t.Errorf("redirect = %q", response.Header.Get("HX-Redirect"))
	}
	want := "sqlupdate:users:map[id:7]:rev1:map[seen:{2026-01-01 false false}]"
	if len(writes) != 1 || writes[0] != want {
		t.Fatalf("writes = %q, want %q", writes, want)
	}
	// Nothing changed: no write at all.
	writes = nil
	form = url.Values{"f.name": {"line1\nline2"}, "n.seen": {"on"}, "revision": {"rev1"}}
	response, _ = c.do(http.MethodPut, "/c/lite/sql/main/users/row?k.id=7", headers, form)
	expectStatus(t, response, 200)
	if len(writes) != 0 {
		t.Fatalf("unchanged form wrote %q", writes)
	}
}

func TestUpdateWithStaleRevisionConflicts(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{})
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPut, "/c/lite/sql/main/users/row?k.id=7", headers, url.Values{"f.name": {"mine"}, "revision": {"old"}})
	expectStatus(t, response, http.StatusConflict)
	if !strings.Contains(body, "changed by someone else") || len(writes) != 0 {
		t.Fatalf("body=%s writes=%q", body, writes)
	}
}

func TestWriteErrorsAreShownToTheUser(t *testing.T) {
	cases := []struct {
		err    error
		status int
		text   string
	}{
		{fmt.Errorf("%w: ERROR: null value in column \"name\"", sqldb.ErrBadValue), http.StatusBadRequest, "null value in column"},
		{sqldb.ErrReadOnly, http.StatusForbidden, "read-only"},
		{sqldb.ErrNoPrimaryKey, http.StatusBadRequest, "no primary key"},
	}
	for _, test := range cases {
		backend := editBackend(nil)
		backend.err = test.err
		c := newClient(t, backend, web.Options{})
		headers := hxHeaders(t, c)
		response, body := c.do(http.MethodPost, "/c/lite/sql/main/users/rows", headers, url.Values{"f.name": {"x"}})
		if response.StatusCode != test.status || !strings.Contains(body, test.text) {
			t.Errorf("%v: status %d body %s", test.err, response.StatusCode, body)
		}
	}
}

func TestDeleteRecord(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{})
	headers := hxHeaders(t, c)
	response, _ := c.do(http.MethodDelete, "/c/lite/sql/main/users/row?k.id=7&ret=page%3D3", headers, nil)
	expectStatus(t, response, 200)
	if response.Header.Get("HX-Redirect") != "/c/lite/sql/main/users?page=3" || len(writes) != 1 || writes[0] != "sqldelete:users:map[id:7]" {
		t.Fatalf("redirect %q writes %q", response.Header.Get("HX-Redirect"), writes)
	}
	// Writes need a CSRF token.
	response, _ = c.do(http.MethodDelete, "/c/lite/sql/main/users/row?k.id=7", http.Header{"Hx-Request": {"true"}}, nil)
	expectStatus(t, response, http.StatusForbidden)
}

func TestNoDeleteAndReadOnlyModesBlockSQLWrites(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{NoDelete: true})
	headers := hxHeaders(t, c)
	c.do(http.MethodDelete, "/c/lite/sql/main/users/row?k.id=7", headers, nil)
	_, body := c.get("/c/lite/sql/main/users/row?k.id=7")
	if len(writes) != 0 || strings.Contains(body, "Delete record") {
		t.Fatalf("no-delete: writes=%q body has delete=%v", writes, strings.Contains(body, "Delete record"))
	}
	c = newClient(t, editBackend(&writes), web.Options{ReadOnly: true})
	headers = hxHeaders(t, c)
	c.do(http.MethodPost, "/c/lite/sql/main/users/rows", headers, url.Values{"f.name": {"x"}})
	c.do(http.MethodPut, "/c/lite/sql/main/users/row?k.id=7", headers, url.Values{"f.name": {"x"}})
	if len(writes) != 0 {
		t.Fatalf("read-only mode wrote: %q", writes)
	}
}

func TestMissingRecordRedirectsBack(t *testing.T) {
	backend := editBackend(nil)
	backend.err = sqldb.ErrNotFound
	c := newClient(t, backend, web.Options{})
	response, _ := c.get("/c/lite/sql/main/users/row?k.id=99")
	expectStatus(t, response, http.StatusFound)
}
