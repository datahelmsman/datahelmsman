package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/cql"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func cqlBackend(writes *[]string) fakeBackend {
	return fakeBackend{
		writes:      writes,
		connections: []config.Connection{{ID: "wide", Name: "wide", Kind: config.KindCassandra, URI: "cassandra://x:9042"}},
		cqlTabs:     []cql.Table{{Name: "orders"}, {Name: "by_day", View: true}},
		cqlPage:     cql.Page{Columns: []string{"id", "note"}, Rows: [][]string{{"1", "<b>x</b>"}}, Next: "abc"},
	}
}

func TestCQLHomeListsKeyspacesAndTables(t *testing.T) {
	c := newClient(t, cqlBackend(nil), web.Options{})
	response, body := c.get("/c/wide/")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"shop", "orders", "by_day (view)", "/c/wide/cqltable?keyspace=shop&amp;table=orders", `data-panel-url="/c/wide/cqlconsole"`} {
		if !strings.Contains(body, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	for _, forbidden := range []string{"Databases", "sql-nav\"><a", "Collections"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("home contains %q", forbidden)
		}
	}
}

func TestCQLTableEscapesRowsAndPages(t *testing.T) {
	c := newClient(t, cqlBackend(nil), web.Options{})
	_, body := c.get("/c/wide/cqltable?keyspace=shop&table=orders")
	if strings.Contains(body, "<b>x</b>") || !strings.Contains(body, "&lt;b&gt;x&lt;/b&gt;") {
		t.Errorf("row not escaped: %s", body)
	}
	if !strings.Contains(body, "cursor=abc") || !strings.Contains(body, "partition key") {
		t.Errorf("paging or structure missing")
	}
}

func TestCQLConsoleRunsStatement(t *testing.T) {
	var writes []string
	c := newClient(t, cqlBackend(&writes), web.Options{NoDelete: true})
	response, body := c.do(http.MethodPost, "/c/wide/cqlconsole", hxHeaders(t, c), url.Values{"statement": {"SELECT * FROM shop.orders"}})
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "SELECT * FROM shop.orders") || !strings.Contains(body, "more rows exist") {
		t.Errorf("console output: %s", body)
	}
	if got := strings.Join(writes, ","); !strings.Contains(got, "cqlexec:wide:SELECT * FROM shop.orders:true") {
		t.Errorf("calls = %s", got)
	}
}
