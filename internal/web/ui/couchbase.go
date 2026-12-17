package ui

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// CBBucketNode is a bucket in the explorer; TreeURL returns its collections.
type CBBucketNode struct{ Name, TreeURL string }

// CBConnectionTree is the explorer's content below a Couchbase connection.
func CBConnectionTree(homeURL string, buckets []CBBucketNode) elem.Node {
	nodes := make([]elem.Node, 0, len(buckets))
	for _, b := range buckets {
		nodes = append(nodes, elem.Details(attrs.Props{attrs.Class: "tree-node"},
			elem.Summary(nil, Icon("schema"), elem.Text(" "+b.Name)),
			elem.Div(attrs.Props{htmx.HXGet: b.TreeURL, htmx.HXTrigger: "toggle from:closest details once", htmx.HXSwap: "innerHTML"}, elem.Text("loading…"))))
	}
	if len(nodes) == 0 {
		nodes = append(nodes, elem.Em(nil, elem.Text("no buckets")))
	}
	return elem.Div(nil, elem.Div(attrs.Props{attrs.Class: "sql-nav"}, elem.Div(nil, swapLink(homeURL, Labeled("db", "Buckets")...))), elem.Div(nil, nodes...))
}

// CBCollectionLink is a collection as "scope.collection".
type CBCollectionLink struct{ Name, URL string }

// CBCollectionTree lists the collections of a bucket.
func CBCollectionTree(items []CBCollectionLink) elem.Node {
	if len(items) == 0 {
		return elem.Em(nil, elem.Text("no collections"))
	}
	lis := make([]elem.Node, 0, len(items))
	for _, i := range items {
		lis = append(lis, elem.Li(nil, swapLink(i.URL, Labeled("documents", i.Name)...)))
	}
	return elem.Ul(attrs.Props{attrs.Class: "sql-tree"}, lis...)
}

// CBHomePage lists every bucket with its collections.
type CBHomePage struct {
	Crumbs  elem.Node
	Title   string
	Buckets []CBHomeBucket
}

// CBHomeBucket is one bucket of the home page.
type CBHomeBucket struct {
	Name        string
	Collections []CBCollectionLink
}

// CBHome renders the start page of a Couchbase connection.
func CBHome(page CBHomePage) elem.Node {
	children := []elem.Node{page.Crumbs, elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("db"), elem.Text(" "+page.Title))}
	for _, b := range page.Buckets {
		children = append(children, elem.H2(nil, elem.Text(b.Name)), CBCollectionTree(b.Collections))
	}
	if len(page.Buckets) == 0 {
		children = append(children, elem.P(nil, elem.Text("No buckets yet.")))
	}
	return elem.Div(nil, children...)
}

// CBCollectionPage shows one collection: a page of documents.
type CBCollectionPage struct {
	Crumbs                    elem.Node
	Bucket, Scope, Collection string
	Rows                      [][]string
	NextURL                   string
}

// CBCollection renders a collection page. Documents are shown as JSON text.
func CBCollection(page CBCollectionPage) elem.Node {
	rows := make([]elem.Node, 0, len(page.Rows))
	for _, row := range page.Rows {
		cells := make([]elem.Node, 0, len(row))
		for i, v := range row {
			class := ""
			if i == 1 {
				class = "tableContent"
			}
			cells = append(cells, elem.Td(attrs.Props{attrs.Class: class}, elem.Text(v)))
		}
		rows = append(rows, elem.Tr(nil, cells...))
	}
	children := []elem.Node{
		page.Crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("documents"), elem.Text(" "+page.Bucket+"."+page.Scope+"."+page.Collection)),
	}
	if len(rows) == 0 {
		children = append(children, elem.P(nil, elem.Text("No documents.")))
	} else {
		children = append(children, elem.Table(nil, elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("id")), elem.Th(nil, elem.Text("document")))), elem.TBody(nil, rows...)))
	}
	if page.NextURL != "" {
		children = append(children, elem.P(nil, swapLink(page.NextURL, elem.Text("Next page…"))))
	}
	return elem.Div(nil, children...)
}

// CBConsole is the query panel of a Couchbase connection.
func CBConsole(action string) elem.Node {
	return elem.Div(nil,
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action, htmx.HXPost: action, htmx.HXTarget: "#kv-out", htmx.HXSwap: "afterbegin", attrs.Class: "kv-console"},
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "statement", attrs.Placeholder: "SELECT * FROM `bucket`.`scope`.`collection` LIMIT 10   (Enter runs)", "autocomplete": "off", "aria-label": "statement", attrs.Size: "70", attrs.ID: "kv-command"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Run"))),
		elem.Div(attrs.Props{attrs.ID: "kv-out", attrs.Class: "kv-out"}))
}
