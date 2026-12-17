package web

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"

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
		item := ui.ShellConn{ID: view.ID, Home: s.connURL(view.ID), Name: view.Name, Kind: kind, ReadOnly: view.ReadOnly || s.opts.ReadOnly, Mongo: kind == config.KindMongo, Storage: config.IsStorage(kind), KV: config.IsKV(kind), CQL: config.IsCQL(kind), CB: config.IsCB(kind)}
		if view.SSH != nil && kind != config.KindSFTP {
			item.Via = view.SSH.User + "@" + view.SSH.Host
		}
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
	if conn.Via != "" {
		text += " · via ssh " + conn.Via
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
	ctx := s.contextFor(r, conn)
	if isFragmentRequest(r) {
		shell := s.shellFor(r, conn)
		ctx.Status = shell.Status
		// The title and the status bar follow the swap.
		render(w, status, elem.Title(nil, elem.Text(title+" · DataHelmsman")).Render()+ui.ContextRoot(ctx, content).Render()+ui.StatusInfo(shell.Status, true).Render())
		return
	}
	shell := s.shellFor(r, conn)
	ctx.Status = shell.Status
	render(w, status, ui.Workspace(s.opts.BaseURL, title, session.CSRF, s.nav(r, session), shell, ctx, content).Render())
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
	if config.IsStorage(s.backend.ConnectionKind(conn)) {
		s.storageTree(w, r, conn, "")
		return
	}
	if config.IsKV(s.backend.ConnectionKind(conn)) {
		s.kvTree(w, r)
		return
	}
	if config.IsCQL(s.backend.ConnectionKind(conn)) {
		s.cqlTree(w, r)
		return
	}
	if config.IsCB(s.backend.ConnectionKind(conn)) {
		s.cbTree(w, r)
		return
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
		render(w, http.StatusOK, ui.SQLConnectionTree(s.sqlNav(r, conn, readOnly), nodes).Render())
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

// contextFor tells the client which connection and which tab a page belongs
// to. Tables, collections, the console, diagrams and the pipeline designer
// are tabs; forms and lists below them are not, they stay under their tab.
func (s *Server) contextFor(r *http.Request, conn string) ui.Context {
	if conn == "" {
		// The connection list and its form are a tab of their own.
		return ui.Context{Tab: &ui.Tab{Key: s.url("/"), URL: s.url("/"), Title: "Connections", Hint: "Connections", Icon: "db"}}
	}
	ctx := ui.Context{Conn: conn, ConnName: s.backend.ConnectionName(conn), HomeURL: s.connURL(conn), ConnIcon: "db"}
	switch kind := s.backend.ConnectionKind(conn); {
	case config.IsStorage(kind):
		ctx.ConnIcon = "storage"
		if tab, ok := s.storageTab(r, conn); ok {
			ctx.Tab = &tab
		}
		return ctx
	case config.IsKV(kind):
		ctx.ConnIcon = "key"
		ctx.PanelURL, ctx.PanelTitle = s.connURL(conn)+"kvconsole", "Console"
		if tab, ok := s.kvTab(r, conn); ok {
			ctx.Tab = &tab
		}
		return ctx
	case config.IsCB(kind):
		ctx.PanelURL, ctx.PanelTitle = s.connURL(conn)+"cbconsole", "Console"
		if tab, ok := s.cbTab(r, conn); ok {
			ctx.Tab = &tab
		}
		return ctx
	case config.IsCQL(kind):
		ctx.PanelURL, ctx.PanelTitle = s.connURL(conn)+"cqlconsole", "Console"
		if tab, ok := s.cqlTab(r, conn); ok {
			ctx.Tab = &tab
		}
		return ctx
	case !config.IsSQL(kind):
		ctx.ConnIcon = "doc"
	}
	if tab, ok := tabFor(r.URL.Path); ok {
		tab.URL = s.url(strings.TrimPrefix(r.URL.RequestURI(), "/"))
		ctx.Tab = &tab
	}
	if config.IsSQL(s.backend.ConnectionKind(conn)) {
		ctx.PanelURL, ctx.PanelTitle = s.consoleURL(conn)+"?panel=1", "Console"
		ctx.OpenPanel = strings.HasSuffix(r.URL.Path, "/console")
	} else if ctx.Tab != nil && ctx.Tab.Icon == "documents" {
		// The search form of the collection, filled from the current URL.
		ctx.PanelURL, ctx.PanelTitle = s.url(strings.TrimPrefix(r.URL.Path, "/"))+"/query", "Find in "+ctx.Tab.Title
		if r.URL.RawQuery != "" {
			ctx.PanelURL += "?" + r.URL.RawQuery
		}
	}
	return ctx
}

// tabFor recognises the pages that get a tab from their path.
func tabFor(path string) (ui.Tab, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "c" {
		return ui.Tab{}, false
	}
	tab := ui.Tab{Key: path}
	switch {
	case len(parts) == 4 && parts[2] == "erd":
		tab.Title, tab.Icon = "Diagram "+parts[3], "diagram"
	case len(parts) == 5 && parts[2] == "sql":
		tab.Title, tab.Hint, tab.Icon = parts[4], parts[3]+"."+parts[4], "table"
	case len(parts) == 5 && parts[2] == "db":
		tab.Title, tab.Hint, tab.Icon = parts[4], parts[3]+"."+parts[4], "documents"
	case len(parts) == 6 && parts[2] == "db" && parts[5] == "pipeline":
		tab.Title, tab.Hint, tab.Icon = "Pipeline "+parts[4], parts[3]+"."+parts[4], "pipeline"
	default:
		return ui.Tab{}, false
	}
	return tab, true
}

// kvTab gives the key list and every key a tab, keyed by the request.
func (s *Server) kvTab(r *http.Request, conn string) (ui.Tab, bool) {
	base := strings.TrimSuffix(s.connURL(conn), "/")
	switch r.URL.Path {
	case base + "/key":
		name := r.URL.Query().Get("name")
		return ui.Tab{Key: r.URL.Path + "?name=" + url.QueryEscape(name), URL: r.URL.RequestURI(), Title: name, Hint: name, Icon: "key"}, name != ""
	case base + "/keys", base + "/", base:
		return ui.Tab{Key: r.URL.RequestURI(), URL: r.URL.RequestURI(), Title: "Keys", Hint: "Keys", Icon: "key"}, true
	}
	return ui.Tab{}, false
}
