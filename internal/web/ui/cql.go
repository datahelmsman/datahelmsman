package ui

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// CQLKeyspaceNode is a keyspace in the explorer; TreeURL returns its tables.
type CQLKeyspaceNode struct{ Name, TreeURL string }

// CQLConnectionTree is the explorer's content below a Cassandra connection.
func CQLConnectionTree(homeURL string, keyspaces []CQLKeyspaceNode) elem.Node {
	nodes := make([]elem.Node, 0, len(keyspaces))
	for _, ks := range keyspaces {
		nodes = append(nodes, elem.Details(attrs.Props{attrs.Class: "tree-node"},
			elem.Summary(nil, Icon("schema"), elem.Text(" "+ks.Name)),
			elem.Div(attrs.Props{htmx.HXGet: ks.TreeURL, htmx.HXTrigger: "toggle from:closest details once", htmx.HXSwap: "innerHTML"}, elem.Text("loading…"))))
	}
	if len(nodes) == 0 {
		nodes = append(nodes, elem.Em(nil, elem.Text("no keyspaces")))
	}
	return elem.Div(nil, elem.Div(attrs.Props{attrs.Class: "sql-nav"}, elem.Div(nil, swapLink(homeURL, Labeled("db", "Keyspaces")...))), elem.Div(nil, nodes...))
}

// CQLTableLink is a table of a keyspace.
type CQLTableLink struct {
	Name, URL string
	View      bool
}

// CQLTableTree lists the tables of a keyspace.
func CQLTableTree(tables []CQLTableLink) elem.Node {
	if len(tables) == 0 {
		return elem.Em(nil, elem.Text("no tables"))
	}
	items := make([]elem.Node, 0, len(tables))
	for _, t := range tables {
		label := t.Name
		if t.View {
			label += " (view)"
		}
		items = append(items, elem.Li(nil, swapLink(t.URL, Labeled("table", label)...)))
	}
	return elem.Ul(attrs.Props{attrs.Class: "sql-tree"}, items...)
}

// CQLHomePage lists every keyspace with its tables.
type CQLHomePage struct {
	Crumbs    elem.Node
	Title     string
	Keyspaces []CQLHomeKeyspace
}

// CQLHomeKeyspace is one keyspace of the home page.
type CQLHomeKeyspace struct {
	Name   string
	Tables []CQLTableLink
}

// CQLHome renders the start page of a Cassandra connection.
func CQLHome(page CQLHomePage) elem.Node {
	children := []elem.Node{page.Crumbs, elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("db"), elem.Text(" "+page.Title))}
	for _, ks := range page.Keyspaces {
		children = append(children, elem.H2(nil, elem.Text(ks.Name)), CQLTableTree(ks.Tables))
	}
	if len(page.Keyspaces) == 0 {
		children = append(children, elem.P(nil, elem.Text("No keyspaces yet. Create one in the console below.")))
	}
	return elem.Div(nil, children...)
}

// CQLColumnRow is a column of the structure box.
type CQLColumnRow struct{ Name, Type, Kind string }

// CQLTablePage shows one table: structure, definition and a page of rows.
type CQLTablePage struct {
	Crumbs          elem.Node
	Keyspace, Table string
	Columns         []CQLColumnRow
	Indexes         []string
	DDL             string
	RowColumns      []string
	Rows            [][]string
	NextURL         string
	ViewNote        bool
}

// CQLTable renders a table page. Rows are text: CQL values are shown, not
// edited; changes go through the console.
func CQLTable(page CQLTablePage) elem.Node {
	cols := make([]elem.Node, 0, len(page.Columns))
	for _, c := range page.Columns {
		cols = append(cols, elem.Tr(nil, elem.Td(nil, elem.Text(c.Name)), elem.Td(nil, elem.Text(c.Type)), elem.Td(nil, elem.Text(c.Kind))))
	}
	head := make([]elem.Node, 0, len(page.RowColumns))
	for _, c := range page.RowColumns {
		head = append(head, elem.Th(nil, elem.Text(c)))
	}
	rows := make([]elem.Node, 0, len(page.Rows))
	for _, row := range page.Rows {
		cells := make([]elem.Node, 0, len(row))
		for _, v := range row {
			cells = append(cells, elem.Td(attrs.Props{attrs.Class: "tableContent"}, elem.Text(v)))
		}
		rows = append(rows, elem.Tr(nil, cells...))
	}
	children := []elem.Node{
		page.Crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("table"), elem.Text(" "+page.Keyspace+"."+page.Table)),
		elem.Details(attrs.Props{"open": "true"}, elem.Summary(nil, elem.Text("Columns")),
			elem.Table(nil, elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("column")), elem.Th(nil, elem.Text("type")), elem.Th(nil, elem.Text("key")))), elem.TBody(nil, cols...))),
	}
	if len(page.Indexes) > 0 {
		items := make([]elem.Node, 0, len(page.Indexes))
		for _, i := range page.Indexes {
			items = append(items, elem.Li(nil, elem.Text(i)))
		}
		children = append(children, elem.Details(nil, elem.Summary(nil, elem.Text("Indexes")), elem.Ul(nil, items...)))
	}
	children = append(children, elem.Details(nil, elem.Summary(nil, elem.Text("Definition")), elem.Pre(attrs.Props{attrs.Class: "preview-text"}, elem.Text(page.DDL))),
		elem.H2(nil, elem.Text("Rows")))
	if len(rows) == 0 {
		children = append(children, elem.P(nil, elem.Text("No rows.")))
	} else {
		children = append(children, elem.Table(nil, elem.THead(nil, elem.Tr(nil, head...)), elem.TBody(nil, rows...)))
	}
	if page.NextURL != "" {
		children = append(children, elem.P(nil, swapLink(page.NextURL, elem.Text("Next page…"))))
	}
	return elem.Div(nil, children...)
}

// CQLConsole is the query panel of a Cassandra connection.
func CQLConsole(action string) elem.Node {
	return elem.Div(nil,
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action, htmx.HXPost: action, htmx.HXTarget: "#kv-out", htmx.HXSwap: "afterbegin", attrs.Class: "kv-console"},
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "statement", attrs.Placeholder: "SELECT * FROM keyspace.table LIMIT 10   (Enter runs)", "autocomplete": "off", "aria-label": "statement", attrs.Size: "70", attrs.ID: "kv-command"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Run"))),
		elem.Div(attrs.Props{attrs.ID: "kv-out", attrs.Class: "kv-out"}))
}

// CQLConsoleResult is one answer of the CQL console.
func CQLConsoleResult(statement string, columns []string, rows [][]string, note string, failed bool) elem.Node {
	class := "kv-result"
	if failed {
		class += " kv-error"
	}
	children := []elem.Node{elem.Strong(nil, elem.Text("> "+statement))}
	switch {
	case failed || len(columns) == 0:
		text := note
		if text == "" {
			text = "OK"
		}
		children = append(children, elem.Pre(nil, elem.Text(text)))
	default:
		head := make([]elem.Node, 0, len(columns))
		for _, c := range columns {
			head = append(head, elem.Th(nil, elem.Text(c)))
		}
		body := make([]elem.Node, 0, len(rows))
		for _, row := range rows {
			cells := make([]elem.Node, 0, len(row))
			for _, v := range row {
				cells = append(cells, elem.Td(nil, elem.Text(v)))
			}
			body = append(body, elem.Tr(nil, cells...))
		}
		children = append(children, elem.Table(nil, elem.THead(nil, elem.Tr(nil, head...)), elem.TBody(nil, body...)))
		if note != "" {
			children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(note)))
		}
	}
	return elem.Div(attrs.Props{attrs.Class: class}, children...)
}
