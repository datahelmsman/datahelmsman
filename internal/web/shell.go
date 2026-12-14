package web

import (
	"log/slog"
	"net/http"
	"net/url"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// shellFor describes the explorer: every connection the user may use, and
// the one the page is about.
func (s *Server) shellFor(r *http.Request, conn string) ui.Shell {
	shell := ui.Shell{Active: conn}
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		kind := view.EffectiveKind()
		item := ui.ShellConn{ID: view.ID, Name: view.Name, Kind: kind, ReadOnly: view.ReadOnly || s.opts.ReadOnly, Mongo: !config.IsSQL(kind)}
		shell.Conns = append(shell.Conns, item)
		if view.ID == conn {
			shell.Status = statusText(item)
		}
	}
	return shell
}

func statusText(conn ui.ShellConn) string {
	text := conn.Name + " · " + conn.Kind
	if conn.ReadOnly {
		text += " · read-only"
	}
	return text
}

// workspace renders content inside the IDE layout, or alone for htmx swaps
// into #content. Pages of connections use it for both kinds; what is inside
// stays specific to documents or tables.
func (s *Server) workspace(w http.ResponseWriter, r *http.Request, status int, title string, content elem.Node) {
	w.Header().Add("Vary", "HX-Request")
	session := s.sessions.get(w, r)
	if flash := s.sessions.takeFlash(session); flash != "" {
		content = elem.Div(nil, elem.P(attrs.Props{attrs.Role: "status"}, elem.Text(flash)), content)
	}
	content = ui.InjectCSRF(content, session.CSRF)
	conn := r.PathValue("conn")
	if isFragmentRequest(r) {
		shell := s.shellFor(r, conn)
		// The title and the status bar follow the swap.
		render(w, status, elem.Title(nil, elem.Text(title+" · DataCraft")).Render()+content.Render()+ui.StatusInfo(shell.Status, true).Render())
		return
	}
	render(w, status, ui.Workspace(s.opts.BaseURL, title, session.CSRF, s.nav(r, session), s.shellFor(r, conn), content).Render())
}

// connTree is the explorer's content below one connection.
func (s *Server) connTree(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	readOnly := s.opts.ReadOnly
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		if view.ID == conn {
			readOnly = readOnly || view.ReadOnly
		}
	}
	if config.IsSQL(s.backend.ConnectionKind(conn)) {
		schemas, err := s.backend.SQLSchemas(r.Context(), conn)
		if err != nil {
			s.treeFail(w, err, conn)
			return
		}
		nodes := make([]ui.SQLSchemaNode, 0, len(schemas))
		for _, schema := range schemas {
			nodes = append(nodes, ui.SQLSchemaNode{Name: schema, TreeURL: s.sqlTreeURL(conn, schema)})
		}
		render(w, http.StatusOK, ui.SQLConnectionTree(s.sqlNav(conn, readOnly), nodes).Render())
		return
	}
	names, err := s.backend.Databases(r.Context(), conn)
	if err != nil {
		s.treeFail(w, err, conn)
		return
	}
	nodes := make([]ui.MongoDBNode, 0, len(names))
	for _, name := range names {
		nodes = append(nodes, ui.MongoDBNode{Name: name, TreeURL: s.url("c/" + url.PathEscape(conn) + "/mongotree/" + url.PathEscape(name))})
	}
	render(w, http.StatusOK, ui.MongoConnectionTree(s.connURL(conn), nodes).Render())
}

// mongoTree lists the collections of one database for the explorer.
func (s *Server) mongoTree(w http.ResponseWriter, r *http.Request) {
	conn, database := r.PathValue("conn"), r.PathValue("db")
	names, err := s.backend.Collections(r.Context(), conn, database)
	if err != nil {
		s.treeFail(w, err, conn)
		return
	}
	links := make([]ui.Link, 0, len(names))
	for _, name := range names {
		links = append(links, ui.Link{Label: name, URL: s.collURL(conn, database, name)})
	}
	render(w, http.StatusOK, ui.MongoCollectionTree(links).Render())
}

// treeFail answers an explorer request that could not be served. The
// explorer shows the text in place of the branch; details stay in the log.
func (s *Server) treeFail(w http.ResponseWriter, err error, conn string) {
	slog.Error("explorer request failed", "connection", conn, "error", err)
	render(w, http.StatusOK, elem.Em(attrs.Props{attrs.Class: "hint"}, elem.Text("could not load")).Render())
}
