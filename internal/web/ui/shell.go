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
	ReadOnly       bool
	// Mongo is true for document databases; every other kind is a SQL engine.
	Mongo bool
}

// Shell is the state around the content of a connection page: the explorer
// with all connections, the active one and the status bar.
type Shell struct {
	Conns  []ShellConn
	Active string
	// Status describes the active connection for the status bar.
	Status string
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
	if conn.Mongo {
		return "doc"
	}
	return "db"
}

// explorer lists the connections; the active one is open and loads its tree
// at once, the others when they are opened.
func explorer(baseURL string, shell Shell) elem.Node {
	nodes := make([]elem.Node, 0, len(shell.Conns))
	for _, conn := range shell.Conns {
		props := attrs.Props{attrs.Class: "tree-conn"}
		trigger := "toggle from:closest details once"
		if conn.ID == shell.Active {
			props["open"] = "true"
			trigger = "load"
		}
		label := []elem.Node{Icon(kindIcon(conn)), elem.Text(" " + conn.Name)}
		if conn.ReadOnly {
			label = append(label, elem.Span(attrs.Props{attrs.Class: "badge"}, elem.Text("read-only")))
		}
		nodes = append(nodes, elem.Details(props,
			elem.Summary(attrs.Props{attrs.Title: conn.Kind}, label...),
			elem.Div(attrs.Props{htmx.HXGet: baseURL + "c/" + url.PathEscape(conn.ID) + "/tree", htmx.HXTrigger: trigger, htmx.HXSwap: "innerHTML"},
				elem.Text("loading…")),
		))
	}
	if len(nodes) == 0 {
		nodes = append(nodes, elem.Em(nil, elem.Text("no connections")))
	}
	return elem.Aside(attrs.Props{attrs.ID: "explorer", attrs.Class: "ide-explorer"}, nodes...)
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
func Workspace(baseURL, title, csrfToken string, nav *Nav, shell Shell, content elem.Node) *elem.Element {
	return document(baseURL, title, csrfToken, "ide-page",
		Sprite(),
		navBar(baseURL, csrfToken, nav),
		elem.Div(attrs.Props{attrs.Class: "ide-shell"},
			explorer(baseURL, shell),
			elem.Section(attrs.Props{attrs.ID: "content", attrs.Class: "ide-content"}, content),
			elem.Footer(attrs.Props{attrs.ID: "status", attrs.Class: "ide-status"},
				StatusInfo(shell.Status, false), elem.Span(attrs.Props{attrs.Class: "spacer"}), elem.Span(attrs.Props{attrs.ID: "status-info"})),
		),
	)
}
