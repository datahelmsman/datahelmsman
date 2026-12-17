package ui

import (
	"net/url"
	"strings"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// KVKeyRow is one key of a listing.
type KVKeyRow struct {
	Name, Type, TTL, OpenURL string
}

// KVStat is one figure of the server's INFO shown on the key page.
type KVStat struct{ Label, Value string }

// KVKeysPage lists keys matching a pattern.
type KVKeysPage struct {
	Crumbs elem.Node
	Title  string
	// Pattern is the glob the user searched for; SearchAction is where the
	// form goes. NextURL continues the scan, empty at its end.
	Pattern, SearchAction, NextURL string
	Rows                           []KVKeyRow
	Stats                          []KVStat
	InfoURL                        string
	// NewAction is empty on read-only connections.
	NewAction string
	// DeletePrefixAction removes everything matching the prefix; empty when
	// not allowed or when the pattern is not a plain prefix.
	DeletePrefixAction, DeletePrefixLabel string
}

// KVKeys renders the key list.
func KVKeys(page KVKeysPage) elem.Node {
	children := []elem.Node{page.Crumbs, elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("key"), elem.Text(" "+page.Title))}
	if len(page.Stats) > 0 {
		stats := make([]elem.Node, 0, len(page.Stats))
		for _, stat := range page.Stats {
			stats = append(stats, elem.Span(attrs.Props{attrs.Class: "kv-stat"}, elem.Strong(nil, elem.Text(stat.Value)), elem.Text(" "+stat.Label)))
		}
		if page.InfoURL != "" {
			stats = append(stats, swapLink(page.InfoURL, elem.Text("Server info")))
		}
		children = append(children, elem.P(attrs.Props{attrs.Class: "kv-stats"}, stats...))
	}
	children = append(children, elem.Form(attrs.Props{attrs.Method: "get", attrs.Action: page.SearchAction, htmx.HXGet: page.SearchAction, htmx.HXTarget: "#content", htmx.HXPushURL: "true", attrs.Class: "sql-search"},
		elem.Input(attrs.Props{attrs.Type: "search", attrs.Name: "pattern", attrs.Value: page.Pattern, attrs.Placeholder: "pattern, e.g. user:* (glob: * ? [a-z])", "aria-label": "key pattern", attrs.Size: "40"}),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Search"))))
	if len(page.Rows) == 0 {
		children = append(children, elem.P(nil, elem.Text("No keys found.")))
	} else {
		rows := make([]elem.Node, 0, len(page.Rows))
		for _, row := range page.Rows {
			rows = append(rows, elem.Tr(nil,
				elem.Td(nil, swapLink(row.OpenURL, elem.Text(row.Name))),
				elem.Td(nil, elem.Text(row.Type)),
				elem.Td(attrs.Props{attrs.Class: "num"}, elem.Text(row.TTL))))
		}
		children = append(children, elem.Table(nil,
			elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("key")), elem.Th(nil, elem.Text("type")), elem.Th(nil, elem.Text("ttl")))),
			elem.TBody(nil, rows...)))
	}
	if page.NextURL != "" {
		children = append(children, elem.P(nil, swapLink(page.NextURL, elem.Text("Scan further…"))))
	}
	children = append(children, ErrorSlot())
	if page.DeletePrefixAction != "" {
		children = append(children, DropButton(page.DeletePrefixAction, page.DeletePrefixLabel, "Delete every key that starts with this prefix? This cannot be undone."))
	}
	if page.NewAction != "" {
		children = append(children, elem.H2(nil, elem.Text("New string key")),
			actionForm("post", page.NewAction,
				text("name", "key name"),
				elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "value", attrs.Placeholder: "value", attrs.Size: "30"}),
				elem.Input(attrs.Props{attrs.Type: "number", attrs.Name: "ttl", attrs.Placeholder: "ttl seconds (empty: none)", attrs.Min: "1"}),
				elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create"))))
	}
	return elem.Div(nil, children...)
}

// KVKeyPage is one key with its value.
type KVKeyPage struct {
	Crumbs     elem.Node
	Name, Type string
	TTL        string
	TTLSeconds string
	Size       string
	String     string
	Binary     bool
	Items      []string
	Pairs      [][2]string
	// PairHeads names the two columns of Pairs ("field", "value" or
	// "member", "score").
	PairHeads [2]string
	Entries   []KVEntry
	Truncated bool
	// The actions are empty when the change is not allowed.
	SetAction, HashSetAction, HashDeleteAction, TTLAction, DeleteAction string
}

// KVEntry is one stream entry.
type KVEntry struct {
	ID     string
	Fields [][2]string
}

// KVKey renders a key: its value by type and the forms that change it.
func KVKey(page KVKeyPage) elem.Node {
	meta := page.Type + " · " + page.Size + " · ttl " + page.TTL
	children := []elem.Node{page.Crumbs, elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("key"), elem.Text(" "+page.Name)), elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(meta))}
	if page.Truncated {
		children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Only the first elements are shown.")))
	}
	switch page.Type {
	case "string":
		switch {
		case page.Binary:
			children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Binary value, not shown.")))
		case page.SetAction != "":
			children = append(children, actionForm("put", page.SetAction,
				elem.Textarea(attrs.Props{attrs.Name: "value", attrs.Rows: "8", attrs.Class: "kv-value", "aria-label": "value"}, elem.Text(page.String)),
				elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save"))))
		default:
			children = append(children, elem.Pre(attrs.Props{attrs.Class: "preview-text"}, elem.Text(page.String)))
		}
	case "hash", "zset":
		rows := make([]elem.Node, 0, len(page.Pairs))
		for _, pair := range page.Pairs {
			cells := []elem.Node{elem.Td(nil, elem.Text(pair[0])), elem.Td(nil, elem.Text(pair[1]))}
			if page.Type == "hash" && page.HashDeleteAction != "" {
				cells = append(cells, elem.Td(attrs.Props{attrs.Class: "row-actions"}, DropButton(page.HashDeleteAction+"&field="+queryEscape(pair[0]), "Delete", "Delete field "+pair[0]+"?")))
			}
			rows = append(rows, elem.Tr(nil, cells...))
		}
		children = append(children, elem.Table(nil, elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text(page.PairHeads[0])), elem.Th(nil, elem.Text(page.PairHeads[1])))), elem.TBody(nil, rows...)))
		if page.Type == "hash" && page.HashSetAction != "" {
			children = append(children, actionForm("post", page.HashSetAction, text("field", "field"), text("value", "value"), elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Set field"))))
		}
	case "list", "set":
		items := make([]elem.Node, 0, len(page.Items))
		for _, item := range page.Items {
			items = append(items, elem.Li(nil, elem.Text(item)))
		}
		children = append(children, elem.Ol(attrs.Props{attrs.Class: "kv-items"}, items...))
	case "stream":
		for _, entry := range page.Entries {
			var fields []string
			for _, f := range entry.Fields {
				fields = append(fields, f[0]+"="+f[1])
			}
			children = append(children, elem.Pre(attrs.Props{attrs.Class: "preview-text"}, elem.Text(entry.ID+"  "+strings.Join(fields, "  "))))
		}
	}
	children = append(children, ErrorSlot())
	if page.TTLAction != "" {
		children = append(children, actionForm("post", page.TTLAction,
			elem.Input(attrs.Props{attrs.Type: "number", attrs.Name: "ttl", attrs.Value: page.TTLSeconds, attrs.Placeholder: "seconds (empty: no expiry)", attrs.Min: "1", "aria-label": "ttl in seconds"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Set expiry"))))
	}
	if page.DeleteAction != "" {
		children = append(children, DropButton(page.DeleteAction, "Delete key", "Delete "+page.Name+"? This cannot be undone."))
	}
	return elem.Div(nil, children...)
}

// KVInfoPage shows INFO sections.
func KVInfoPage(crumbs elem.Node, sections []KVInfoSection) elem.Node {
	children := []elem.Node{crumbs, elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("key"), elem.Text(" Server info"))}
	for _, section := range sections {
		rows := make([]elem.Node, 0, len(section.Rows))
		for _, row := range section.Rows {
			rows = append(rows, elem.Tr(nil, elem.Td(nil, elem.Text(row[0])), elem.Td(nil, elem.Text(row[1]))))
		}
		children = append(children, elem.H2(nil, elem.Text(section.Name)), elem.Table(nil, elem.TBody(nil, rows...)))
	}
	return elem.Div(nil, children...)
}

// KVInfoSection is one INFO section.
type KVInfoSection struct {
	Name string
	Rows [][2]string
}

// KVTreeNode is a folder or a key in the explorer.
type KVTreeNode struct {
	Name, Count string
	Folder      bool
	OpenURL     string
	TreeURL     string
}

// KVTree is the explorer's content of one level of the keyspace.
func KVTree(homeURL string, nodes []KVTreeNode, truncated bool) elem.Node {
	items := make([]elem.Node, 0, len(nodes)+2)
	if homeURL != "" {
		items = append(items, elem.Div(attrs.Props{attrs.Class: "sql-nav"}, elem.Div(nil, swapLink(homeURL, Labeled("key", "Keys")...))))
	}
	for _, node := range nodes {
		if node.Folder {
			items = append(items, elem.Details(attrs.Props{attrs.Class: "tree-node"},
				elem.Summary(nil, swapLink(node.OpenURL, Labeled("folder", node.Name+" ("+node.Count+")")...)),
				elem.Div(attrs.Props{htmx.HXGet: node.TreeURL, htmx.HXTrigger: "toggle from:closest details once", htmx.HXSwap: "innerHTML"}, elem.Text("loading…"))))
			continue
		}
		items = append(items, elem.Div(attrs.Props{attrs.Class: "tree-file"}, swapLink(node.OpenURL, Labeled("text", node.Name)...)))
	}
	if len(nodes) == 0 {
		items = append(items, elem.Em(nil, elem.Text("no keys")))
	}
	if truncated {
		items = append(items, elem.Em(attrs.Props{attrs.Class: "hint"}, elem.Text("only part of the keyspace was scanned")))
	}
	return elem.Div(nil, items...)
}

// KVConsole is the query panel of a key-value connection: one command line,
// the answers collect below it.
func KVConsole(action string) elem.Node {
	return elem.Div(nil,
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action, htmx.HXPost: action, htmx.HXTarget: "#kv-out", htmx.HXSwap: "afterbegin", "hx-on::after-request": "this.reset()", attrs.Class: "kv-console"},
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "command", attrs.Placeholder: "GET key   (Enter runs)", "autocomplete": "off", "aria-label": "command", attrs.Size: "60", attrs.ID: "kv-command"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Run"))),
		elem.Div(attrs.Props{attrs.ID: "kv-out", attrs.Class: "kv-out"}))
}

// KVConsoleResult is one answer of the console, newest on top.
func KVConsoleResult(command, output string, failed bool) elem.Node {
	class := "kv-result"
	if failed {
		class += " kv-error"
	}
	return elem.Div(attrs.Props{attrs.Class: class}, elem.Strong(nil, elem.Text("> "+command)), elem.Pre(nil, elem.Text(output)))
}

func queryEscape(s string) string { return url.QueryEscape(s) }
