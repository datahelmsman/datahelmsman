package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestBulkFormOffersInputsOnlyForAddressableRows(t *testing.T) {
	c := newClient(t, editBackend(nil), web.Options{})
	response, body := c.get("/c/lite/sql/main/users/bulk")
	expectStatus(t, response, 200)
	for _, want := range []string{`name="k0:id"`, `name="v0:name"`, `name="o0:name"`, `name="z0:seen"`, `name="x0"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form lacks %q:\n%s", want, body)
		}
	}
	// The key column and the row without a key are text.
	for _, absent := range []string{`name="v0:id"`, `name="v1:name"`, `name="x1"`} {
		if strings.Contains(body, absent) {
			t.Errorf("form has %q", absent)
		}
	}
	_, body = c.get("/c/lite/sql/main/users")
	if !strings.Contains(body, "/c/lite/sql/main/users/bulk") {
		t.Errorf("no link to the page editor: %s", body)
	}
}

func TestBulkApplySendsOnlyChangedRowsInOneCall(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{})
	headers := hxHeaders(t, c)
	form := url.Values{
		"ret": {"page=2"},
		// Row 0: name changed. Row 1: untouched. Row 2: deleted. Row 3: set to NULL.
		"k0:id": {"7"}, "v0:name": {"Ada"}, "o0:name": {"x"},
		"k1:id": {"8"}, "v1:name": {"same"}, "o1:name": {"same"},
		"k2:id": {"9"}, "x2": {"on"}, "v2:name": {"ignored"}, "o2:name": {"y"},
		"k3:id": {"10"}, "v3:name": {"keep"}, "o3:name": {"keep"}, "z3:name": {"on"},
	}
	response, _ := c.do(http.MethodPost, "/c/lite/sql/main/users/bulk", headers, form)
	expectStatus(t, response, 200)
	if got := response.Header.Get("HX-Redirect"); got != "/c/lite/sql/main/users?page=2" {
		t.Errorf("redirect = %q", got)
	}
	want := []string{
		"apply:map[id:7] delete=false values=map[name:{Ada false false}] original=map[name:{x false false}]",
		"apply:map[id:9] delete=true values=map[] original=map[]",
		"apply:map[id:10] delete=false values=map[name:{keep true false}] original=map[name:{keep false false}]",
	}
	if strings.Join(writes, "\n") != strings.Join(want, "\n") {
		t.Errorf("writes:\n%s\nwant:\n%s", strings.Join(writes, "\n"), strings.Join(want, "\n"))
	}
}

func TestBulkApplyWithoutChangesAndErrors(t *testing.T) {
	var writes []string
	c := newClient(t, editBackend(&writes), web.Options{})
	headers := hxHeaders(t, c)
	response, _ := c.do(http.MethodPost, "/c/lite/sql/main/users/bulk", headers, url.Values{"k0:id": {"7"}, "v0:name": {"x"}, "o0:name": {"x"}})
	expectStatus(t, response, 200)
	if len(writes) != 0 {
		t.Errorf("an unchanged page wrote: %v", writes)
	}

	backend := editBackend(nil)
	backend.err = sqldb.ErrConflict
	c = newClient(t, backend, web.Options{})
	response, _ = c.do(http.MethodPost, "/c/lite/sql/main/users/bulk", hxHeaders(t, c), url.Values{"k0:id": {"7"}, "v0:name": {"y"}, "o0:name": {"x"}})
	expectStatus(t, response, http.StatusConflict)

	// NoDelete ignores the delete ticks.
	writes = nil
	c = newClient(t, editBackend(&writes), web.Options{NoDelete: true})
	_, _ = c.do(http.MethodPost, "/c/lite/sql/main/users/bulk", hxHeaders(t, c), url.Values{"k0:id": {"7"}, "x0": {"on"}})
	if len(writes) != 0 {
		t.Errorf("NoDelete let a delete through: %v", writes)
	}
}
