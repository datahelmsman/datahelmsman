package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/cql"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) cqlTableURL(conn, keyspace, table, cursor string) string {
	u := s.connURL(conn) + "cqltable?keyspace=" + url.QueryEscape(keyspace) + "&table=" + url.QueryEscape(table)
	if cursor != "" {
		u += "&cursor=" + url.QueryEscape(cursor)
	}
	return u
}

func (s *Server) cqlTables(r *http.Request, conn, keyspace string) ([]ui.CQLTableLink, error) {
	tables, err := s.backend.CQLTables(r.Context(), conn, keyspace)
	if err != nil {
		return nil, err
	}
	out := make([]ui.CQLTableLink, 0, len(tables))
	for _, t := range tables {
		out = append(out, ui.CQLTableLink{Name: t.Name, View: t.View, URL: s.cqlTableURL(conn, keyspace, t.Name, "")})
	}
	return out, nil
}

// cqlHome lists the keyspaces and their tables.
func (s *Server) cqlHome(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	names, err := s.backend.CQLKeyspaces(r.Context(), conn)
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	page := ui.CQLHomePage{Crumbs: s.crumbs(conn, "", ""), Title: s.backend.ConnectionName(conn)}
	for _, name := range names {
		tables, err := s.cqlTables(r, conn, name)
		if err != nil {
			s.fail(w, r, err, conn, "")
			return
		}
		page.Keyspaces = append(page.Keyspaces, ui.CQLHomeKeyspace{Name: name, Tables: tables})
	}
	s.workspace(w, r, http.StatusOK, page.Title, ui.CQLHome(page))
}

// cqlTable shows the structure and one page of rows of a table.
func (s *Server) cqlTable(w http.ResponseWriter, r *http.Request) {
	conn, q := r.PathValue("conn"), r.URL.Query()
	keyspace, table := q.Get("keyspace"), q.Get("table")
	st, err := s.backend.CQLDescribe(r.Context(), conn, keyspace, table)
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	rows, err := s.backend.CQLRead(r.Context(), conn, keyspace, table, q.Get("cursor"))
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	page := ui.CQLTablePage{Crumbs: s.crumbs(conn, "", ""), Keyspace: keyspace, Table: table, DDL: st.DDL(), RowColumns: rows.Columns, Rows: rows.Rows}
	for _, c := range st.Columns {
		page.Columns = append(page.Columns, ui.CQLColumnRow{Name: c.Name, Type: c.Type, Kind: c.Kind})
	}
	for _, i := range st.Indexes {
		page.Indexes = append(page.Indexes, i.Name+" on "+i.Target)
	}
	if rows.Next != "" {
		page.NextURL = s.cqlTableURL(conn, keyspace, table, rows.Next)
	}
	s.workspace(w, r, http.StatusOK, keyspace+"."+table, ui.CQLTable(page))
}

// cqlTree is the explorer's content: keyspaces, or the tables of one.
func (s *Server) cqlTree(w http.ResponseWriter, r *http.Request) {
	conn, keyspace := r.PathValue("conn"), r.URL.Query().Get("keyspace")
	if keyspace != "" {
		tables, err := s.cqlTables(r, conn, keyspace)
		if err != nil {
			s.treeFail(w, err, conn)
			return
		}
		render(w, http.StatusOK, ui.CQLTableTree(tables).Render())
		return
	}
	names, err := s.backend.CQLKeyspaces(r.Context(), conn)
	if err != nil {
		s.treeFail(w, err, conn)
		return
	}
	nodes := make([]ui.CQLKeyspaceNode, 0, len(names))
	for _, n := range names {
		nodes = append(nodes, ui.CQLKeyspaceNode{Name: n, TreeURL: s.connURL(conn) + "cqltree?keyspace=" + url.QueryEscape(n)})
	}
	render(w, http.StatusOK, ui.CQLConnectionTree(s.connURL(conn), nodes).Render())
}

// cqlTab gives the home page and every table a tab.
func (s *Server) cqlTab(r *http.Request, conn string) (ui.Tab, bool) {
	base := strings.TrimSuffix(s.connURL(conn), "/")
	switch r.URL.Path {
	case base + "/cqltable":
		q := r.URL.Query()
		title := q.Get("keyspace") + "." + q.Get("table")
		return ui.Tab{Key: r.URL.Path + "?keyspace=" + url.QueryEscape(q.Get("keyspace")) + "&table=" + url.QueryEscape(q.Get("table")), URL: r.URL.RequestURI(), Title: title, Hint: title, Icon: "table"}, q.Get("table") != ""
	case base + "/", base:
		return ui.Tab{Key: r.URL.Path, URL: r.URL.RequestURI(), Title: "Keyspaces", Hint: "Keyspaces", Icon: "db"}, true
	}
	return ui.Tab{}, false
}

func (s *Server) cqlConsolePanel(w http.ResponseWriter, r *http.Request) {
	render(w, http.StatusOK, ui.CQLConsole(s.connURL(r.PathValue("conn"))+"cqlconsole").Render())
}

// cqlConsole runs one statement; refusals and mistakes are answers.
func (s *Server) cqlConsole(w http.ResponseWriter, r *http.Request) {
	conn, text := r.PathValue("conn"), strings.TrimSpace(r.PostFormValue("statement"))
	if text == "" {
		render(w, http.StatusOK, "")
		return
	}
	page, err := s.backend.CQLExec(r.Context(), conn, text, s.opts.ReadOnly, s.opts.NoDelete)
	switch {
	case err == nil:
		note := ""
		if page.Next != "" {
			note = "more rows exist; add LIMIT or a partition key"
		}
		render(w, http.StatusOK, ui.CQLConsoleResult(text, page.Columns, page.Rows, note, false).Render())
	case errors.Is(err, service.ErrBadName), errors.Is(err, service.ErrReadOnlyConnection), errors.Is(err, cql.ErrForbidden), errors.Is(err, cql.ErrBadInput), errors.Is(err, cql.ErrStatement):
		render(w, http.StatusOK, ui.CQLConsoleResult(text, nil, nil, err.Error(), true).Render())
	default:
		s.fail(w, r, err, conn, "")
	}
}
