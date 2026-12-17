package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/cb"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func cbBackend(writes *[]string) fakeBackend {
	return fakeBackend{
		writes:      writes,
		connections: []config.Connection{{ID: "cbc", Name: "cbc", Kind: config.KindCouchbase, URI: "couchbase://x"}},
		cbPage:      cb.Page{Columns: []string{"id", "document"}, Rows: [][]string{{"k1", `{"a":"<b>"}`}}, Next: "50"},
	}
}

func TestCouchbaseHomeAndCollection(t *testing.T) {
	c := newClient(t, cbBackend(nil), web.Options{})
	response, body := c.get("/c/cbc/")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"demo", "shop.orders", "/c/cbc/cbcollection?bucket=demo&amp;scope=shop&amp;collection=orders", `data-panel-url="/c/cbc/cbconsole"`} {
		if !strings.Contains(body, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	_, body = c.get("/c/cbc/cbcollection?bucket=demo&scope=shop&collection=orders")
	if strings.Contains(body, "<b>") || !strings.Contains(body, "&lt;b&gt;") || !strings.Contains(body, "cursor=50") {
		t.Errorf("collection page: %s", body)
	}
}

func TestCouchbaseConsole(t *testing.T) {
	var writes []string
	c := newClient(t, cbBackend(&writes), web.Options{NoDelete: true})
	response, body := c.do(http.MethodPost, "/c/cbc/cbconsole", hxHeaders(t, c), url.Values{"statement": {"SELECT 1"}})
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "SELECT 1") || !strings.Contains(strings.Join(writes, ","), "cbexec:cbc:SELECT 1:true") {
		t.Errorf("body %s calls %v", body, writes)
	}
}
