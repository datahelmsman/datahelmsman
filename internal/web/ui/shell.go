package ui

import (
	"net/url"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// ShellConn is one connection in the explorer.
type ShellConn struct {
	ID, Name, Kind string
	// Home is the connection's start page.
	Home string
	// Via is "user@host" of the SSH jump host, empty without a tunnel.
	Via      string
	ReadOnly bool
	// Mongo is true for document databases, Storage for S3 and SFTP; every
	// other kind is a SQL engine.
	Mongo, Storage, KV, CQL, CB bool
}

// Shell is the state around the content of a connection page: the explorer
// with all connections, the active one and the status bar.
type Shell struct {
	Conns  []ShellConn
	Active string
	// Status describes the active connection for the status bar.
	Status string
}

// Tab is a page the user can come back to: a table, a collection, the
// console or a diagram. Key identifies it without the query string.
type Tab struct {
	Key, URL, Title, Hint, Icon string
}

// Context says which connection and which tab the content belongs to. tabs.js
// reads it to keep the two tab bars up to date.
type Context struct {
	Conn, ConnName, ConnIcon string
	// HomeURL opens the connection's start page.
	HomeURL string
	// Tab is nil for pages that are not tabs of their own (forms, lists).
	Tab *Tab
	// PanelURL is the query panel's content for this page (the SQL console,
	// the search form of a collection); empty when the page has none.
	PanelURL, PanelTitle string
	// OpenPanel asks the client to show the panel, e.g. on /console.
	OpenPanel bool
	// Status is the status bar text of the connection.
	Status string
}

// ContextRoot wraps the content of a connection page. It is replaced with
// every swap of #content, which is how tabs.js notices where the user is.
func ContextRoot(ctx Context, content elem.Node) elem.Node {
	props := attrs.Props{
		attrs.ID: "ctx", attrs.Class: "ctx", "data-status": ctx.Status, "data-conn": ctx.Conn, "data-conn-name": ctx.ConnName, "data-conn-icon": ctx.ConnIcon, "data-home": ctx.HomeURL,
	}
	props["data-panel-url"], props["data-panel-title"] = ctx.PanelURL, ctx.PanelTitle
	if ctx.OpenPanel {
		props["data-panel-open"] = "true"
	}
	if ctx.Tab != nil {
		props["data-tab-key"], props["data-tab-url"], props["data-tab-title"] = ctx.Tab.Key, ctx.Tab.URL, ctx.Tab.Title
		props["data-tab-hint"], props["data-tab-icon"] = ctx.Tab.Hint, ctx.Tab.Icon
	}
	return elem.Div(props, content)
}

// tabLink is one tab of a bar. tabs.js draws the same markup from the
// browser's list of open tabs; the server only knows the current one.
func tabLink(url, title, hint, icon, conn string) elem.Node {
	return elem.Span(attrs.Props{attrs.Class: "tab active"},
		elem.A(attrs.Props{attrs.Href: url, htmx.HXGet: url, htmx.HXTarget: "#content", htmx.HXPushURL: "true", attrs.Title: hint},
			Icon(icon), elem.Text(" "+title), elem.Small(attrs.Props{attrs.Class: "tab-conn"}, elem.Text(conn))))
}

// paneTabs is the tab bar of a pane. The server draws only the current tab.
func paneTabs(ctx Context) elem.Node {
	bar := elem.Div(attrs.Props{attrs.ID: "item-tabs", attrs.Class: "tabbar pane-tabs"})
	if ctx.Tab != nil {
		bar = elem.Div(attrs.Props{attrs.ID: "item-tabs", attrs.Class: "tabbar pane-tabs"}, tabLink(ctx.Tab.URL, ctx.Tab.Title, ctx.Tab.Hint, ctx.Tab.Icon, ctx.ConnName))
	}
	return elem.Div(attrs.Props{attrs.Class: "pane-head"}, bar,
		elem.Div(attrs.Props{attrs.Class: "pane-actions"},
			elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "tab-x", "data-pane-action": "split", attrs.Title: "Split: open this tab in a new pane to the right", "aria-label": "Split right"}, Icon("split")),
			elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "tab-x pane-close", "data-pane-action": "close", attrs.Title: "Close this pane", "aria-label": "Close pane"}, elem.Text("×"))))
}

// pane is one column of the main area: its own tabs, content and query
// panel. Only the focused pane carries the ids #content, #panel and so on;
// panes.js moves them when the focus changes.
func pane(ctx Context, content elem.Node, focused bool) elem.Node {
	class := "pane"
	if focused {
		class += " focused"
	}
	return elem.Section(attrs.Props{attrs.Class: class},
		paneTabs(ctx),
		elem.Div(attrs.Props{attrs.ID: "content", attrs.Class: "ide-content pane-content"}, ContextRoot(ctx, content)),
		queryPanel())
}

// MongoDBNode is one database in the explorer; TreeURL returns the fragment
// with its collections.
type MongoDBNode struct {
	Name    string
	TreeURL string
}

// MongoConnectionTree is the explorer's content below a MongoDB connection.
func MongoConnectionTree(homeURL string, databases []MongoDBNode) elem.Node {
	nodes := make([]elem.Node, 0, len(databases))
	for _, database := range databases {
		nodes = append(nodes, elem.Details(attrs.Props{attrs.Class: "tree-node"},
			elem.Summary(nil, Icon("schema"), elem.Text(" "+database.Name)),
			elem.Div(attrs.Props{htmx.HXGet: database.TreeURL, htmx.HXTrigger: "toggle from:closest details once", htmx.HXSwap: "innerHTML"},
				elem.Text("loading…")),
		))
	}
	if len(nodes) == 0 {
		nodes = append(nodes, elem.Em(nil, elem.Text("no databases")))
	}
	return elem.Div(nil,
		elem.Div(attrs.Props{attrs.Class: "sql-nav"}, elem.Div(nil, swapLink(homeURL, Labeled("db", "Databases")...))),
		elem.Div(nil, nodes...))
}

// MongoCollectionTree lists the collections of one database.
func MongoCollectionTree(collections []Link) elem.Node {
	if len(collections) == 0 {
		return elem.Em(nil, elem.Text("no collections"))
	}
	items := make([]elem.Node, 0, len(collections))
	for _, link := range collections {
		items = append(items, elem.Li(nil, swapLink(link.URL, Labeled("documents", link.Label)...)))
	}
	return elem.Ul(attrs.Props{attrs.Class: "sql-tree"}, items...)
}

func kindIcon(conn ShellConn) string {
	if conn.Storage {
		return "storage"
	}
	if conn.KV {
		return "key"
	}
	if conn.CQL || conn.CB {
		return "db"
	}
	if conn.Mongo {
		return "doc"
	}
	return "db"
}

// treeTitle names what the lower explorer pane lists for a connection.
func treeTitle(conn ShellConn) string {
	switch {
	case conn.Storage:
		return "Buckets and files"
	case conn.Mongo:
		return "Databases and collections"
	case conn.KV:
		return "Keys"
	case conn.CB:
		return "Buckets and collections"
	case conn.CQL:
		return "Keyspaces and tables"
	}
	return "Tables, views"
}

// explorer has two panes like a database IDE: the connections on top and,
// below, what the selected connection contains. shell.js loads the tree of
// another connection into #explorer-tree when one is selected.
func explorer(baseURL string, shell Shell) elem.Node {
	items := make([]elem.Node, 0, len(shell.Conns))
	var active *ShellConn
	for i, conn := range shell.Conns {
		class := "ex-conn"
		if conn.ID == shell.Active {
			class += " active"
			active = &shell.Conns[i]
		}
		label := []elem.Node{Icon(kindIcon(conn)), elem.Text(" " + conn.Name)}
		if conn.ReadOnly {
			label = append(label, elem.Span(attrs.Props{attrs.Class: "badge"}, elem.Text("read-only")))
		}
		label = append(label, elem.Span(attrs.Props{attrs.Class: "ex-kind"}, elem.Text(conn.Kind)))
		items = append(items, elem.Li(nil, elem.A(attrs.Props{
			attrs.Href: conn.Home, attrs.Class: class, attrs.Title: "Click to select, double-click to open",
			"data-conn": conn.ID, "data-tree": baseURL + "c/" + url.PathEscape(conn.ID) + "/tree", "data-tree-title": treeTitle(conn),
		}, label...)))
	}
	var top elem.Node = elem.Ul(attrs.Props{attrs.ID: "ex-conn-list", attrs.Class: "ex-list"}, items...)
	if len(items) == 0 {
		top = elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("No connections yet. "),
			elem.A(attrs.Props{attrs.Href: baseURL}, elem.Text("New connection")))
	}
	tree := elem.Div(attrs.Props{attrs.ID: "explorer-tree", attrs.Class: "ex-tree-body"},
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Select a connection.")))
	title := "Tables, views"
	if active != nil {
		title = treeTitle(*active)
		tree = elem.Div(attrs.Props{attrs.ID: "explorer-tree", attrs.Class: "ex-tree-body", "data-conn": active.ID,
			htmx.HXGet: baseURL + "c/" + url.PathEscape(active.ID) + "/tree", htmx.HXTrigger: "load", htmx.HXSwap: "innerHTML"},
			elem.Text("loading…"))
	}
	return elem.Aside(attrs.Props{attrs.ID: "explorer", attrs.Class: "ide-explorer"},
		elem.Section(attrs.Props{attrs.Class: "ex-pane ex-conns", "aria-label": "Connections"},
			elem.Div(attrs.Props{attrs.Class: "ex-head"},
				elem.Strong(nil, elem.Text("Connections")), elem.Span(attrs.Props{attrs.Class: "spacer"}),
				elem.A(attrs.Props{attrs.Href: baseURL, htmx.HXGet: baseURL, htmx.HXTarget: "#content", htmx.HXPushURL: "true", attrs.Class: "ex-btn", attrs.Title: "New connection", "aria-label": "New connection"}, elem.Text("+")),
				elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "ex-btn", "data-ex-reload": "conns", attrs.Title: "Reload", "aria-label": "Reload"}, elem.Text("\u21bb"))),
			exFilter("Search connection", "#ex-conn-list"),
			elem.Div(attrs.Props{attrs.Class: "ex-scroll"}, top)),
		elem.Div(attrs.Props{attrs.Class: "ex-grip", attrs.Title: "Drag to resize", "data-ex-grip": "true"}),
		elem.Section(attrs.Props{attrs.Class: "ex-pane ex-objects", "aria-label": "Objects"},
			elem.Div(attrs.Props{attrs.Class: "ex-head"},
				elem.Strong(attrs.Props{attrs.ID: "ex-tree-title"}, elem.Text(title)), elem.Span(attrs.Props{attrs.Class: "spacer"}),
				elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "ex-btn", "data-ex-reload": "tree", attrs.Title: "Reload", "aria-label": "Reload"}, elem.Text("\u21bb"))),
			exFilter("Filter tree", "#explorer-tree"),
			elem.Div(attrs.Props{attrs.Class: "ex-scroll"}, tree)))
}

// filterInput narrows the entries of the element it points at; shell.js does
// the filtering in the browser.
func exFilter(placeholder, target string) elem.Node {
	return elem.Input(attrs.Props{attrs.Type: "search", attrs.Class: "ex-filter", attrs.Placeholder: placeholder, "aria-label": placeholder, "data-filter": target, attrs.Autocomplete: "off"})
}

// queryPanel is the area below the content for SQL and MongoDB queries. Its
// body is loaded by shell.js from the page's PanelURL.
func queryPanel() elem.Node {
	return elem.Section(attrs.Props{attrs.ID: "panel", attrs.Class: "ide-panel pane-panel", "aria-label": "Queries"},
		elem.Div(attrs.Props{attrs.Class: "panel-grip", attrs.Title: "Drag to resize", "data-panel-grip": "true"}),
		elem.Div(attrs.Props{attrs.Class: "panel-head"},
			elem.Strong(attrs.Props{attrs.ID: "panel-title", attrs.Class: "panel-title"}, elem.Text("Queries")),
			elem.Span(attrs.Props{attrs.Class: "spacer"}),
			elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "tab-x", "data-toggle": "panel", attrs.Title: "Hide the panel", "aria-label": "Hide the panel"}, elem.Text("×"))),
		elem.Div(attrs.Props{attrs.ID: "panel-body", attrs.Class: "panel-body"}, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Nothing to query on this page."))))
}

// StatusInfo is the connection part of the status bar. It is swapped out of
// band when htmx moves to another connection.
func StatusInfo(text string, oob bool) elem.Node {
	props := attrs.Props{attrs.ID: "status-conn"}
	if oob {
		props[htmx.HXSwapOOB] = "true"
	}
	return elem.Span(props, elem.Text(text))
}

// Workspace is the IDE layout of a connection page: menu bar, explorer,
// content and status bar. The content is the only part htmx swaps.
func Workspace(baseURL, title, csrfToken string, nav *Nav, shell Shell, ctx Context, content elem.Node) *elem.Element {
	return document(baseURL, title, csrfToken, "ide-page",
		Sprite(),
		navBar(baseURL, csrfToken, nav),
		elem.Div(attrs.Props{attrs.Class: "ide-shell"},
			explorer(baseURL, shell),
			elem.Div(attrs.Props{attrs.Class: "ide-main"},
				elem.Div(attrs.Props{attrs.Class: "panes"}, pane(ctx, content, true))),
			elem.Footer(attrs.Props{attrs.ID: "status", attrs.Class: "ide-status"},
				StatusInfo(shell.Status, false), elem.Span(attrs.Props{attrs.Class: "spacer"}), elem.Span(attrs.Props{attrs.ID: "status-info"}),
				elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "status-btn", "data-toggle": "panel", attrs.Title: "Show or hide the query panel (Ctrl+`)"}, Icon("console"), elem.Text(" Queries"))),
		),
		// New panes are copies of this one.
		elem.Template(attrs.Props{attrs.ID: "pane-template"}, pane(Context{}, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Nothing open here yet: pick an item in the explorer.")), false)),
	)
}
