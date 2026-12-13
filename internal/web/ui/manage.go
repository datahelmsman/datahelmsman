package ui

import (
	"strconv"
	"time"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// ErrorSlot is where failed htmx actions on a page show their message.
func ErrorSlot() elem.Node { return elem.Div(attrs.Props{attrs.ID: "manage-error"}) }

func text(name, placeholder string) elem.Node {
	return elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: name, attrs.Placeholder: placeholder})
}

// actionForm posts (or, with method "put", puts) the fields; errors land in
// the page's error slot. Without JavaScript the POST variant still works.
func actionForm(method, action string, children ...elem.Node) elem.Node {
	props := attrs.Props{attrs.Method: "post", attrs.Action: action, htmx.HXTarget: "#manage-error"}
	switch method {
	case "put":
		props[htmx.HXPut] = action
	default:
		props[htmx.HXPost] = action
	}
	return elem.Form(props, children...)
}

// DropButton deletes the thing at action after a confirmation.
func DropButton(action, label, confirm string) elem.Node {
	return elem.Button(attrs.Props{
		attrs.Type: "button", htmx.HXDelete: action, htmx.HXTarget: "#manage-error", htmx.HXConfirm: confirm,
	}, elem.Text(label))
}

// CreateDatabaseForm creates a database together with its first collection.
func CreateDatabaseForm(action string) elem.Node {
	return actionForm("post", action,
		text("database", "new database name"),
		text("collection", "first collection (optional)"),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create database")),
	)
}

// CreateCollectionForm creates an empty collection.
func CreateCollectionForm(action string) elem.Node {
	return actionForm("post", action,
		text("collection", "new collection name"),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create collection")),
	)
}

// RenameForm renames a collection.
func RenameForm(action, current string) elem.Node {
	return actionForm("put", action,
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "collection", attrs.Value: current}),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Rename")),
	)
}

// DeleteMatchingForm deletes the documents matching a query.
func DeleteMatchingForm(action string) elem.Node {
	return elem.Form(attrs.Props{
		attrs.Method: "post", attrs.Action: action, htmx.HXPost: action, htmx.HXTarget: "#manage-error",
		htmx.HXConfirm: "Delete all documents matching this query?",
	},
		elem.Textarea(attrs.Props{attrs.Name: "query", attrs.Rows: "2", attrs.Placeholder: "{field: value}"}, elem.Text("")),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Delete matching documents")),
	)
}

// CopyForm copies a database (Collection empty) or one collection to another
// database, possibly on another connection.
func CopyForm(action, sourceDB, collection string, connections []Link, current string) elem.Node {
	options := make([]elem.Node, 0, len(connections))
	for _, connection := range connections {
		props := attrs.Props{attrs.Value: connection.URL}
		if connection.URL == current {
			props[attrs.Selected] = "true"
		}
		options = append(options, elem.Option(props, elem.Text(connection.Label)))
	}
	label := "Copy database to…"
	if collection != "" {
		label = "Copy collection to…"
	}
	return actionForm("post", action,
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "sourceDB", attrs.Value: sourceDB}),
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "collection", attrs.Value: collection}),
		elem.Span(nil, elem.Text(label+" ")),
		elem.Select(attrs.Props{attrs.Name: "destConn"}, options...),
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "destDB", attrs.Value: sourceDB, attrs.Placeholder: "target database"}),
		elem.Input(attrs.Props{attrs.Type: "checkbox", attrs.Name: "overwrite", attrs.Value: "on", attrs.ID: "overwrite-" + collection}),
		elem.Label(attrs.Props{attrs.For: "overwrite-" + collection}, elem.Text("replace existing collections")),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Copy")),
	)
}

// IndexRow is one index for display.
type IndexRow struct {
	Name, Keys string
	Unique     bool
	Size       int64
	// DropAction is empty for the _id index, which cannot be dropped.
	DropAction string
}

// Indexes lists a collection's indexes with an add form.
func Indexes(rows []IndexRow, addAction string) elem.Node {
	body := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		size := "–"
		if row.Size >= 0 {
			size = strconv.FormatInt(row.Size, 10) + " bytes"
		}
		unique := ""
		if row.Unique {
			unique = "unique"
		}
		cells := []elem.Node{
			elem.Td(nil, elem.Text(row.Name)), elem.Td(nil, elem.Text(row.Keys)),
			elem.Td(nil, elem.Text(unique)), elem.Td(nil, elem.Text(size)),
		}
		if row.DropAction != "" {
			cells = append(cells, elem.Td(nil, DropButton(row.DropAction, "Drop", "Drop index "+row.Name+"?")))
		} else {
			cells = append(cells, elem.Td(nil))
		}
		body = append(body, elem.Tr(nil, cells...))
	}
	return elem.Div(nil,
		elem.H3(nil, elem.Text("Indexes")),
		elem.Table(nil, elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Name")), elem.Th(nil, elem.Text("Keys")), elem.Th(nil, elem.Text("")), elem.Th(nil, elem.Text("Size")), elem.Th(nil))),
			elem.TBody(nil, body...)),
		actionForm("post", addAction,
			text("index", "{field: 1}"),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create index")),
		),
	)
}

// ManagePanel wraps collection management controls in a collapsed section.
func ManagePanel(children ...elem.Node) elem.Node {
	return elem.Details(nil, append([]elem.Node{elem.Summary(nil, elem.Text("Manage collection")), ErrorSlot()}, children...)...)
}

// TaskRow is one background task for display.
type TaskRow struct {
	ID          int
	Description string
	Detail      string
	State       string
	Copied      int64
	Total       int64
	Err         string
	Started     time.Time
	CancelURL   string
}

// Tasks renders the task list. While any task runs the fragment polls itself;
// once everything has finished it stops, so idle pages make no requests.
func Tasks(rows []TaskRow, listURL string) elem.Node {
	running := false
	items := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		parts := []elem.Node{elem.Strong(nil, elem.Text(row.Description)), elem.Text(" – " + row.State)}
		if row.Detail != "" {
			parts = append(parts, elem.Text(" ("+row.Detail+")"))
		}
		if row.Total >= 0 {
			parts = append(parts, elem.Text(" "), elem.Progress(attrs.Props{attrs.Value: strconv.FormatInt(row.Copied, 10), attrs.Max: strconv.FormatInt(max(row.Total, 1), 10)}),
				elem.Text(" "+strconv.FormatInt(row.Copied, 10)+"/"+strconv.FormatInt(row.Total, 10)))
		}
		if row.Err != "" {
			parts = append(parts, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(row.Err)))
		}
		if row.State == "running" {
			running = true
			parts = append(parts, elem.Text(" "), elem.Button(attrs.Props{
				attrs.Type: "button", htmx.HXPost: row.CancelURL, htmx.HXTarget: "#tasks", htmx.HXSwap: "outerHTML",
			}, elem.Text("Cancel")))
		}
		items = append(items, elem.Li(nil, parts...))
	}
	props := attrs.Props{attrs.ID: "tasks"}
	if running {
		props[htmx.HXGet] = listURL
		props[htmx.HXTrigger] = "every 1s"
		props[htmx.HXSwap] = "outerHTML"
	}
	if len(items) == 0 {
		return elem.Div(props, elem.P(nil, elem.Text("No background tasks.")))
	}
	return elem.Div(props, elem.Ul(nil, items...))
}

// ImportForm uploads a mongoexport-style JSON file into the collection.
func ImportForm(action string) elem.Node {
	return elem.Form(attrs.Props{
		attrs.Method: "post", attrs.Action: action, "enctype": "multipart/form-data",
		htmx.HXPost: action, htmx.HXEncoding: "multipart/form-data", htmx.HXTarget: "#manage-error",
	},
		elem.Label(attrs.Props{attrs.For: "import-file"}, elem.Text("Import JSON (one document per line, or an array) ")),
		elem.Input(attrs.Props{attrs.Type: "file", attrs.Name: "import-file", attrs.ID: "import-file", attrs.Accept: ".json,.jsonl,.ndjson,application/json", attrs.Required: "true"}),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Import")),
	)
}
