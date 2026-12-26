package ui

import (
	"sort"
	"strconv"
	"strings"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// SQLSchemaNode is one schema in the explorer. TreeURL returns the fragment
// with its tables.
type SQLSchemaNode struct {
	Name    string
	TreeURL string
}

// SQLTableNode is one table or view in the explorer.
type SQLTableNode struct {
	Name string
	View bool
	URL  string
}

// SQLNav holds the explorer's entry links; empty URLs are left out.
type SQLNav struct {
	ConsoleURL, NewTableURL, DatabasesURL string
	// SearchURL is the name search (a GET form in the explorer).
	SearchURL string
	// CopyURL opens the copy into another database.
	CopyURL string
	// DiffURL opens the schema comparison.
	DiffURL string
	// DumpURL downloads the whole database (a plain link, not an htmx swap);
	// DumpSaveURL saves it into a storage connection instead.
	DumpURL, DumpSaveURL string
}

func (n SQLNav) render() elem.Node {
	items := []elem.Node{}
	if n.SearchURL != "" {
		items = append(items, elem.Form(attrs.Props{attrs.Method: "get", attrs.Action: n.SearchURL, htmx.HXGet: n.SearchURL, htmx.HXTarget: "#content", htmx.HXPushURL: "true", attrs.Class: "sql-search"},
			elem.Input(attrs.Props{attrs.Type: "search", attrs.Name: "q", attrs.Placeholder: "Search tables, columns…", "aria-label": "Search names", "maxlength": "100"})))
	}
	if n.ConsoleURL != "" {
		// A plain link without the script falls back to a page that opens the
		// panel; shell.js opens it in place.
		items = append(items, elem.Div(nil, elem.A(attrs.Props{attrs.Href: n.ConsoleURL, "data-open-panel": n.ConsoleURL + "?panel=1"}, Labeled("console", "Console")...)))
	}
	for _, entry := range []struct{ icon, label, url string }{
		{"compare", "Compare schemas", n.DiffURL}, {"db", "Copy to…", n.CopyURL}, {"plus", "New table", n.NewTableURL}, {"db", "Databases", n.DatabasesURL},
	} {
		if entry.url != "" {
			items = append(items, elem.Div(nil, swapLink(entry.url, Labeled(entry.icon, entry.label)...)))
		}
	}
	if n.DumpURL != "" {
		dump := []elem.Node{elem.A(attrs.Props{attrs.Href: n.DumpURL}, Labeled("export", "Dump database")...)}
		dump = append(dump, saveLink(Link{SaveURL: n.DumpSaveURL})...)
		items = append(items, elem.Div(nil, dump...))
	}
	return elem.Div(attrs.Props{attrs.Class: "sql-nav"}, items...)
}

// SQLConnectionTree is the explorer's content below a SQL connection: the
// entry links and the schemas, which load their tables when opened.
func SQLConnectionTree(links SQLNav, schemas []SQLSchemaNode) elem.Node {
	eager := len(schemas) == 1
	nodes := make([]elem.Node, 0, len(schemas))
	for _, schema := range schemas {
		props := attrs.Props{attrs.Class: "tree-node"}
		trigger := "toggle from:closest details once" // toggle does not bubble
		if eager {
			props["open"] = "true"
			trigger = "load"
		}
		nodes = append(nodes, elem.Details(props,
			elem.Summary(nil, Icon("schema"), elem.Text(" "+schema.Name)),
			elem.Div(attrs.Props{htmx.HXGet: schema.TreeURL, htmx.HXTrigger: trigger, htmx.HXSwap: "innerHTML"},
				elem.Text("loading…")),
		))
	}
	return elem.Div(nil, links.render(), elem.Div(nil, nodes...))
}

// SQLTree is the fragment listing the tables and views of one schema.
func SQLTree(tables []SQLTableNode, diagramURL string) elem.Node {
	if len(tables) == 0 {
		return elem.Em(nil, elem.Text("no tables"))
	}
	items := make([]elem.Node, 0, len(tables))
	for _, table := range tables {
		icon := "table"
		if table.View {
			icon = "view"
		}
		label := Labeled(icon, table.Name)
		if table.View {
			label = append(label, elem.Span(attrs.Props{attrs.Class: "hint"}, elem.Text(" (view)")))
		}
		items = append(items, elem.Li(nil, swapLink(table.URL, label...)))
	}
	if diagramURL != "" {
		items = append([]elem.Node{elem.Li(attrs.Props{attrs.Class: "sql-tree-diagram"}, swapLink(diagramURL, Labeled("diagram", "Diagram")...))}, items...)
	}
	return elem.Ul(attrs.Props{attrs.Class: "sql-tree"}, items...)
}

// SQLWelcome is the working area before a table is opened.
func SQLWelcome(connName string) elem.Node {
	return elem.Div(nil,
		elem.H1(nil, elem.Text(connName)),
		elem.P(nil, elem.Text("Choose a table in the explorer.")),
	)
}

// SQLTab is one tab of the table view.
type SQLTab struct {
	Label, URL string
	Active     bool
}

func swapLink(url string, children ...elem.Node) elem.Node {
	return elem.A(attrs.Props{
		attrs.Href: url, htmx.HXGet: url, htmx.HXTarget: "#content", htmx.HXPushURL: "true",
	}, children...)
}

// SQLTableHeader shows the table name and its Data | Structure | DDL tabs.
func SQLTableHeader(schema, table string, view bool, tabs []SQLTab, dropAction, dumpURL string, exports, tools []Link) elem.Node {
	title := schema + "." + table
	if view {
		title += " (view)"
	}
	items := make([]elem.Node, 0, len(tabs))
	for _, tab := range tabs {
		class := "sql-tab"
		if tab.Active {
			class += " active"
		}
		link := swapLink(tab.URL, elem.Text(tab.Label))
		link.(*elem.Element).Attrs[attrs.Class] = class
		items = append(items, link)
	}
	head := []elem.Node{elem.H1(nil, elem.Text(title))}
	if dumpURL != "" {
		head = append(head, elem.Span(attrs.Props{attrs.Class: "sql-dump"}, elem.Text("Dump: "),
			elem.A(attrs.Props{attrs.Href: dumpURL}, elem.Text("structure + data")), elem.Text(" · "),
			elem.A(attrs.Props{attrs.Href: dumpURL + "?mode=schema"}, elem.Text("structure")), elem.Text(" · "),
			elem.A(attrs.Props{attrs.Href: dumpURL + "?mode=data"}, elem.Text("data"))))
	}
	if len(exports) > 0 {
		links := []elem.Node{elem.Text("Export rows: ")}
		for index, link := range exports {
			if index > 0 {
				links = append(links, elem.Text(" · "))
			}
			links = append(links, elem.A(attrs.Props{attrs.Href: link.URL}, elem.Text(link.Label)))
			links = append(links, saveLink(link)...)
		}
		head = append(head, elem.Span(attrs.Props{attrs.Class: "sql-dump sql-export"}, links...))
	}
	if len(tools) > 0 {
		var links []elem.Node
		for index, tool := range tools {
			if index > 0 {
				links = append(links, elem.Text(" · "))
			}
			links = append(links, swapLink(tool.URL, linkContent(tool)...))
		}
		head = append(head, elem.Span(attrs.Props{attrs.Class: "sql-dump sql-export"}, links...))
	}
	if dropAction != "" {
		kind := "table"
		if view {
			kind = "view"
		}
		head = append(head, elem.Button(attrs.Props{
			attrs.Type: "button", htmx.HXDelete: dropAction, htmx.HXTarget: "#sql-error",
			htmx.HXConfirm: "Drop " + kind + " " + title + "? This deletes its data and cannot be undone.",
		}, elem.Text("Drop "+kind)))
	}
	return elem.Div(attrs.Props{attrs.Class: "sql-head"},
		elem.Div(attrs.Props{attrs.Class: "sql-title"}, head...),
		elem.Div(attrs.Props{attrs.ID: "sql-error"}),
		elem.Div(attrs.Props{attrs.Class: "sql-tabs"}, items...),
	)
}

// SQLCell is one displayed value.
type SQLCell struct {
	Text                    string
	Null, Binary, Truncated bool
	// Href links a foreign key value to the row it refers to; empty for none.
	Href string
}

// SQLMatch is an active column = value condition, with the URL that removes it.
type SQLMatch struct {
	Label, ClearURL string
}

// SQLRelation is a foreign key in the structure tab: its definition and a link
// to the table on the other side.
type SQLRelation struct {
	Name, Definition string
	// Target names the other table; URL opens it.
	Target, URL string
}

// SQLGridColumn is a column header; SortURL toggles the sort on it.
type SQLGridColumn struct {
	Name, Type string
	PK         bool
	SortURL    string
	// Mark is ▲, ▼ or empty.
	Mark string
}

// SQLGrid is the data tab: filter bar, grid and paging.
type SQLGrid struct {
	Columns []SQLGridColumn
	Rows    [][]SQLCell
	// Action is the table URL the filter form submits to.
	Action string
	// Where and Order are the user's filter fragments, Size the page size.
	Where, Order string
	Size         int
	// Hidden carries state that the filter form keeps (sort, dir).
	Hidden map[string]string
	// Matches are the active foreign key conditions.
	Matches []SQLMatch
	// Error is a filter problem to show above the grid.
	Error string
	// Summary reads like "1–50 of 1200".
	Summary          string
	PrevURL, NextURL string
	// ReadOnlyNote explains why rows cannot be edited, if so.
	ReadOnlyNote string
	// NewURL opens the insert form; empty when inserting is not possible.
	NewURL string
	// EditURLs has one entry per row; empty entries have no edit link.
	EditURLs []string
}

func filterInput(name, label, value, placeholder string) elem.Node {
	return elem.Label(attrs.Props{attrs.Class: "sql-filter"},
		elem.Span(nil, elem.Text(label)),
		elem.Input(attrs.Props{
			attrs.Type: "text", attrs.Name: name, attrs.Value: value, attrs.Placeholder: placeholder,
			"autocomplete": "off", "spellcheck": "false",
		}),
	)
}

// SQLDataView renders the grid with its filter bar.
func SQLDataView(grid SQLGrid) elem.Node {
	form := []elem.Node{
		filterInput("where", "WHERE", grid.Where, "id > 10 AND name LIKE 'a%'"),
		filterInput("order", "ORDER BY", grid.Order, "created_at DESC"),
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "size", attrs.Value: strconv.Itoa(grid.Size)}),
	}
	keys := make([]string, 0, len(grid.Hidden))
	for key := range grid.Hidden {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		form = append(form, elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: key, attrs.Value: grid.Hidden[key]}))
	}
	form = append(form, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Apply")))
	filter := elem.Form(attrs.Props{
		attrs.Method: "get", attrs.Action: grid.Action, attrs.Class: "sql-filterbar",
		htmx.HXGet: grid.Action, htmx.HXTarget: "#content", htmx.HXPushURL: "true",
	}, form...)

	head := make([]elem.Node, 0, len(grid.Columns)+1)
	if len(grid.EditURLs) > 0 {
		head = append(head, elem.Th(nil))
	}
	for _, column := range grid.Columns {
		label := []elem.Node{elem.Text(column.Name + " " + column.Mark)}
		if column.PK {
			label = append([]elem.Node{Icon("key"), elem.Text(" ")}, label...)
		}
		head = append(head, elem.Th(attrs.Props{attrs.Title: column.Type},
			swapLink(column.SortURL, label...),
			elem.Br(nil), elem.Small(nil, elem.Text(column.Type)),
		))
	}
	body := make([]elem.Node, 0, len(grid.Rows))
	for rowIndex, row := range grid.Rows {
		cells := make([]elem.Node, 0, len(row)+1)
		if len(grid.EditURLs) > 0 {
			if url := grid.EditURLs[rowIndex]; url != "" {
				cells = append(cells, elem.Td(nil, swapLink(url, elem.Text("Edit"))))
			} else {
				cells = append(cells, elem.Td(nil))
			}
		}
		for _, cell := range row {
			class := "tableContent"
			if cell.Null {
				class += " sql-null"
			}
			if cell.Binary {
				class += " sql-binary"
			}
			content := elem.Node(elem.Text(cell.Text))
			if cell.Href != "" {
				content = swapLink(cell.Href, content)
			}
			cells = append(cells, elem.Td(attrs.Props{attrs.Class: class}, content))
		}
		body = append(body, elem.Tr(nil, cells...))
	}
	paging := []elem.Node{elem.Span(attrs.Props{attrs.Class: "sql-summary"}, elem.Text(grid.Summary))}
	if grid.NewURL != "" {
		paging = append([]elem.Node{swapLink(grid.NewURL, elem.Text("+ Row"))}, paging...)
	}
	if grid.PrevURL != "" {
		paging = append(paging, swapLink(grid.PrevURL, elem.Text("◀ Previous")))
	}
	if grid.NextURL != "" {
		paging = append(paging, swapLink(grid.NextURL, elem.Text("Next ▶")))
	}
	nodes := []elem.Node{filter}
	if len(grid.Matches) > 0 {
		chips := []elem.Node{elem.Text("Filtered by: ")}
		for _, match := range grid.Matches {
			chips = append(chips, elem.Span(attrs.Props{attrs.Class: "sql-chip"}, elem.Text(match.Label+" "), swapLink(match.ClearURL, elem.Text("✕"))))
		}
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, chips...))
	}
	if grid.Error != "" {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(grid.Error)))
	}
	if grid.ReadOnlyNote != "" {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(grid.ReadOnlyNote)))
	}
	nodes = append(nodes,
		elem.Div(attrs.Props{attrs.Class: "sql-paging"}, paging...),
		elem.Div(attrs.Props{attrs.Class: "sql-scroll"},
			elem.Table(nil, elem.THead(nil, elem.Tr(nil, head...)), elem.TBody(nil, body...))),
	)
	return elem.Div(nil, nodes...)
}

// SQLStructureColumn is one row of the structure tab.
type SQLStructureColumn struct {
	Name, Type, Default, Extra string
	Nullable, PK               bool
}

// SQLStructure is the structure tab: columns, indexes and foreign keys.
type SQLStructure struct {
	Columns     []SQLStructureColumn
	Indexes     [][3]string // name, unique, definition
	ForeignKeys []SQLRelation
	// ReferencedBy lists the foreign keys of other tables that point here.
	ReferencedBy []SQLRelation
}

func yesNo(value bool, yes string) string {
	if value {
		return yes
	}
	return ""
}

// SQLStructureView renders the structure tab.
func SQLStructureView(structure SQLStructure) elem.Node {
	columns := make([]elem.Node, 0, len(structure.Columns))
	for _, column := range structure.Columns {
		columns = append(columns, elem.Tr(nil,
			elem.Td(nil, elem.Text(column.Name)), elem.Td(nil, elem.Text(column.Type)),
			elem.Td(nil, elem.Text(yesNo(column.Nullable, "NULL"))), elem.Td(nil, elem.Text(yesNo(column.PK, "🔑"))),
			elem.Td(nil, elem.Text(column.Default)), elem.Td(nil, elem.Text(column.Extra)),
		))
	}
	nodes := []elem.Node{
		elem.H3(nil, elem.Text("Columns")),
		elem.Table(nil,
			elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Name")), elem.Th(nil, elem.Text("Type")), elem.Th(nil, elem.Text("Nullable")),
				elem.Th(nil, elem.Text("Key")), elem.Th(nil, elem.Text("Default")), elem.Th(nil, elem.Text("Extra")))),
			elem.TBody(nil, columns...)),
	}
	if len(structure.Indexes) > 0 {
		rows := make([]elem.Node, 0, len(structure.Indexes))
		for _, index := range structure.Indexes {
			rows = append(rows, elem.Tr(nil, elem.Td(nil, elem.Text(index[0])), elem.Td(nil, elem.Text(index[1])), elem.Td(nil, elem.Text(index[2]))))
		}
		nodes = append(nodes, elem.H3(nil, elem.Text("Indexes")), elem.Table(nil,
			elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Name")), elem.Th(nil, elem.Text("")), elem.Th(nil, elem.Text("Definition")))),
			elem.TBody(nil, rows...)))
	}
	relations := func(title, target string, list []SQLRelation) {
		if len(list) == 0 {
			return
		}
		rows := make([]elem.Node, 0, len(list))
		for _, key := range list {
			link := elem.Node(elem.Text(key.Target))
			if key.URL != "" {
				link = swapLink(key.URL, link)
			}
			rows = append(rows, elem.Tr(nil, elem.Td(nil, elem.Text(key.Name)), elem.Td(nil, link), elem.Td(nil, elem.Text(key.Definition))))
		}
		nodes = append(nodes, elem.H3(nil, elem.Text(title)), elem.Table(nil,
			elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Name")), elem.Th(nil, elem.Text(target)), elem.Th(nil, elem.Text("Definition")))),
			elem.TBody(nil, rows...)))
	}
	relations("Foreign keys", "References", structure.ForeignKeys)
	relations("Referenced by", "Table", structure.ReferencedBy)
	return elem.Div(nil, nodes...)
}

// SQLDDLView shows the DDL as preformatted text.
func SQLDDLView(ddl string) elem.Node {
	return elem.Pre(attrs.Props{attrs.Class: "sql-ddl"}, elem.Code(nil, elem.Text(ddl)))
}

// SQLField is one input of the record form.
type SQLField struct {
	Name, Type, Value string
	// Null is the initial state of the NULL checkbox.
	Null bool
	// Nullable shows the NULL checkbox; HasDefault shows "use default".
	Nullable, HasDefault bool
	// ReadOnly fields (the key, binary data) are shown but not submitted.
	ReadOnly bool
	// Note explains a read-only field.
	Note string
}

// SQLRecordForm inserts or edits one record.
type SQLRecordForm struct {
	Heading string
	// Method is "post" for insert and "put" for update.
	Method, Action string
	Fields         []SQLField
	// Revision and Ret are hidden fields: the conflict token of the loaded
	// row and the grid view to return to.
	Revision, Ret string
	// DeleteAction is empty when deleting is not allowed.
	DeleteAction string
	BackURL      string
	// Insert switches on the "use default" boxes.
	Insert bool
}

func checkbox(name, label string, checked bool) elem.Node {
	props := attrs.Props{attrs.Type: "checkbox", attrs.Name: name, attrs.Value: "on"}
	if checked {
		props[attrs.Checked] = "true"
	}
	return elem.Label(attrs.Props{attrs.Class: "sql-check"}, elem.Input(props), elem.Text(" "+label))
}

// SQLRecordFormView renders the record form.
func SQLRecordFormView(form SQLRecordForm) elem.Node {
	rows := make([]elem.Node, 0, len(form.Fields))
	for _, field := range form.Fields {
		label := elem.Td(nil, elem.Strong(nil, elem.Text(field.Name)), elem.Br(nil), elem.Small(nil, elem.Text(field.Type)))
		var input elem.Node
		switch {
		case field.ReadOnly:
			input = elem.Td(nil, elem.Pre(attrs.Props{attrs.Class: "sql-readonly"}, elem.Text(field.Value)), elem.Small(nil, elem.Text(field.Note)))
		default:
			props := attrs.Props{attrs.Name: "f." + field.Name, attrs.Rows: "1", attrs.Class: "sql-input", "spellcheck": "false"}
			rowCount := strings.Count(field.Value, "\n") + 1
			if rowCount > 1 || len(field.Value) > 80 {
				props[attrs.Rows] = strconv.Itoa(min(rowCount+1, 12))
			}
			cell := []elem.Node{elem.Textarea(props, elem.Text(field.Value))}
			if field.Nullable {
				cell = append(cell, checkbox("n."+field.Name, "NULL", field.Null))
			}
			if form.Insert && field.HasDefault {
				cell = append(cell, checkbox("d."+field.Name, "default", true))
			}
			input = elem.Td(nil, cell...)
		}
		rows = append(rows, elem.Tr(nil, label, input))
	}
	buttons := []elem.Node{swapLink(form.BackURL, elem.Text("Back"))}
	for _, field := range form.Fields {
		if !field.ReadOnly {
			buttons = []elem.Node{elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save")), swapLink(form.BackURL, elem.Text("Cancel"))}
			break
		}
	}
	hidden := []elem.Node{
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "revision", attrs.Value: form.Revision}),
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "ret", attrs.Value: form.Ret}),
	}
	props := attrs.Props{attrs.Method: "post", attrs.Action: form.Action, htmx.HXTarget: "#sql-error"}
	if form.Method == "put" {
		props[htmx.HXPut] = form.Action
	} else {
		props[htmx.HXPost] = form.Action
	}
	children := append(hidden, elem.Table(attrs.Props{attrs.Class: "sql-record"}, elem.TBody(nil, rows...)), elem.Div(attrs.Props{attrs.Class: "sql-buttons"}, buttons...))
	nodes := []elem.Node{elem.H2(nil, elem.Text(form.Heading)), elem.Div(attrs.Props{attrs.ID: "sql-error"}), elem.Form(props, children...)}
	if form.DeleteAction != "" {
		nodes = append(nodes, elem.Button(attrs.Props{
			attrs.Type: "button", htmx.HXDelete: form.DeleteAction, htmx.HXTarget: "#sql-error", htmx.HXConfirm: "Delete this record?",
		}, elem.Text("Delete record")))
	}
	return elem.Div(nil, nodes...)
}

// SQLConsoleForm is the console in the query panel: a script box, a result
// area and the script library.
func SQLConsoleForm(action, script string, library elem.Node, wordsURL string) elem.Node {
	area := elem.Textarea(attrs.Props{
		attrs.Name: "sql", attrs.ID: "sql-text", attrs.Rows: "10", attrs.Class: "sql-input sql-console", "spellcheck": "false", "data-words-url": wordsURL, "autocomplete": "off",
		attrs.Placeholder: "SELECT * FROM …;   Ctrl+Enter runs",
	}, elem.Text(script))
	form := elem.Form(attrs.Props{
		attrs.Method: "post", attrs.Action: action, attrs.ID: "console-form",
		htmx.HXPost: action, htmx.HXTarget: "#console-result", htmx.HXTrigger: "submit, keydown[ctrlKey&&key=='Enter'] from:#sql-text",
	},
		area,
		elem.Div(attrs.Props{attrs.Class: "sql-buttons"},
			elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "mode", attrs.Value: "run"}, elem.Text("Run")),
			elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "mode", attrs.Value: "check"}, elem.Text("Check syntax")),
			elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "mode", attrs.Value: "explain", attrs.Title: "Show the query plan without running the query"}, elem.Text("Explain")),
		),
	)
	nodes := []elem.Node{form, elem.Div(attrs.Props{attrs.ID: "console-result"})}
	if library != nil {
		nodes = append(nodes, library)
	}
	return elem.Div(nil, nodes...)
}

// SQLStatementResult is one statement's outcome in the console.
type SQLStatementResult struct {
	Text, Kind string
	Warnings   []string
	Columns    []SQLGridColumn
	Rows       [][]SQLCell
	HasRows    bool
	Truncated  bool
	// Summary is "3 rows · 12 ms" or "1 row affected · 2 ms".
	Summary string
	Checked bool
	Err     string
}

// SQLConsoleResults renders the outcome of a run.
func SQLConsoleResults(results []SQLStatementResult, exportAction string) elem.Node {
	items := make([]elem.Node, 0, len(results))
	for _, result := range results {
		card := []elem.Node{elem.Pre(attrs.Props{attrs.Class: "sql-statement"}, elem.Code(nil, elem.Text(result.Text)))}
		switch {
		case result.Err != "":
			card = append(card, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(result.Err)))
		case result.Checked:
			card = append(card, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("✓ accepted by the server ("+result.Kind+"), not executed")))
		default:
			card = append(card, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(result.Summary)))
		}
		if result.HasRows {
			head := make([]elem.Node, 0, len(result.Columns))
			for _, column := range result.Columns {
				head = append(head, elem.Th(nil, elem.Text(column.Name), elem.Br(nil), elem.Small(nil, elem.Text(column.Type))))
			}
			body := make([]elem.Node, 0, len(result.Rows))
			for _, row := range result.Rows {
				cells := make([]elem.Node, 0, len(row))
				for _, cell := range row {
					class := "tableContent"
					if cell.Null {
						class += " sql-null"
					}
					cells = append(cells, elem.Td(attrs.Props{attrs.Class: class}, elem.Text(cell.Text)))
				}
				body = append(body, elem.Tr(nil, cells...))
			}
			card = append(card, elem.Div(attrs.Props{attrs.Class: "sql-scroll"},
				elem.Table(nil, elem.THead(nil, elem.Tr(nil, head...)), elem.TBody(nil, body...))))
			if result.Truncated {
				card = append(card, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Only the first rows are shown.")))
			}
			card = append(card, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: exportAction, attrs.Class: "sql-export", "hx-boost": "false"},
				elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "sql", attrs.Value: result.Text}),
				elem.Text("Export all rows: "),
				elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "format", attrs.Value: "csv"}, elem.Text("CSV")),
				elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "format", attrs.Value: "json"}, elem.Text("JSON")),
				elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "format", attrs.Value: "jsonl"}, elem.Text("JSON lines"))))
		}
		items = append(items, elem.Div(attrs.Props{attrs.Class: "sql-result"}, card...))
	}
	return elem.Div(nil, items...)
}

// SQLConsoleConfirm lists the warnings of a script and asks to run it anyway.
func SQLConsoleConfirm(action string, warnings []string) elem.Node {
	items := make([]elem.Node, 0, len(warnings))
	for _, warning := range warnings {
		items = append(items, elem.Li(nil, elem.Text(warning)))
	}
	return elem.Div(attrs.Props{attrs.Class: "sql-confirm"},
		elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text("This script contains dangerous statements:")),
		elem.Ul(nil, items...),
		elem.Button(attrs.Props{
			attrs.Type: "button", htmx.HXPost: action, htmx.HXInclude: "#sql-text", htmx.HXVals: `{"mode": "run", "confirmed": "1"}`,
			htmx.HXTarget: "#console-result",
		}, elem.Text("Run anyway")),
	)
}

// SQLEditorColumn is one row of the table editor.
type SQLEditorColumn struct {
	Name, Type, Default string
	NotNull, PK, Auto   bool
}

// SQLTableEditor is the "new table" form with an optional SQL preview.
type SQLTableEditor struct {
	Action  string
	Schemas []string
	Schema  string
	Name    string
	Types   []string
	Columns []SQLEditorColumn
	// SQL is the previewed statement; Error a problem with the input.
	SQL, Error string
	BackURL    string
}

func editorCheck(name string, checked bool) elem.Node {
	props := attrs.Props{attrs.Type: "checkbox", attrs.Name: name, attrs.Value: "on"}
	if checked {
		props[attrs.Checked] = "true"
	}
	return elem.Input(props)
}

// SQLTableEditorView renders the form; the root element is replaced as a
// whole when columns are added or the SQL is previewed.
func SQLTableEditorView(editor SQLTableEditor) elem.Node {
	options := make([]elem.Node, 0, len(editor.Schemas))
	for _, schema := range editor.Schemas {
		props := attrs.Props{attrs.Value: schema}
		if schema == editor.Schema {
			props[attrs.Selected] = "true"
		}
		options = append(options, elem.Option(props, elem.Text(schema)))
	}
	types := make([]elem.Node, 0, len(editor.Types))
	for _, kind := range editor.Types {
		types = append(types, elem.Option(attrs.Props{attrs.Value: kind}, elem.Text("")))
	}
	rows := make([]elem.Node, 0, len(editor.Columns))
	for index, column := range editor.Columns {
		field := func(name string) string { return "c" + strconv.Itoa(index) + "." + name }
		rows = append(rows, elem.Tr(nil,
			elem.Td(nil, elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: field("name"), attrs.Value: column.Name, attrs.Placeholder: "column", "autocomplete": "off"})),
			elem.Td(nil, elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: field("type"), attrs.Value: column.Type, attrs.Placeholder: "type", "list": "sql-types", "autocomplete": "off"})),
			elem.Td(nil, editorCheck(field("pk"), column.PK)),
			elem.Td(nil, editorCheck(field("notnull"), column.NotNull)),
			elem.Td(nil, editorCheck(field("auto"), column.Auto)),
			elem.Td(nil, elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: field("default"), attrs.Value: column.Default, attrs.Placeholder: "default", "autocomplete": "off"})),
		))
	}
	form := []elem.Node{
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "rows", attrs.Value: strconv.Itoa(len(editor.Columns))}),
		elem.Div(attrs.Props{attrs.Class: "sql-buttons"},
			elem.Label(nil, elem.Text("Schema "), elem.Select(attrs.Props{attrs.Name: "schema"}, options...)),
			elem.Label(nil, elem.Text("Table "), elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "name", attrs.Value: editor.Name, attrs.Placeholder: "table name", attrs.Required: "true"})),
		),
		elem.Table(attrs.Props{attrs.Class: "sql-record"},
			elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Column")), elem.Th(nil, elem.Text("Type")), elem.Th(nil, elem.Text("PK")),
				elem.Th(nil, elem.Text("Not null")), elem.Th(nil, elem.Text("Auto")), elem.Th(nil, elem.Text("Default")))),
			elem.TBody(nil, rows...)),
		elem.Datalist(attrs.Props{attrs.ID: "sql-types"}, types...),
		elem.Div(attrs.Props{attrs.Class: "sql-buttons"},
			elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "mode", attrs.Value: "addrow"}, elem.Text("+ Column")),
			elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "mode", attrs.Value: "preview"}, elem.Text("Preview SQL")),
			elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "mode", attrs.Value: "create"}, elem.Text("Create table")),
			swapLink(editor.BackURL, elem.Text("Cancel")),
		),
	}
	nodes := []elem.Node{elem.H1(nil, elem.Text("New table"))}
	if editor.Error != "" {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(editor.Error)))
	}
	nodes = append(nodes, elem.Form(attrs.Props{
		attrs.Method: "post", attrs.Action: editor.Action, htmx.HXPost: editor.Action, htmx.HXTarget: "#table-editor", htmx.HXSwap: "outerHTML",
	}, form...))
	if editor.SQL != "" {
		nodes = append(nodes, elem.Pre(attrs.Props{attrs.Class: "sql-ddl"}, elem.Code(nil, elem.Text(editor.SQL+";"))))
	}
	return elem.Div(attrs.Props{attrs.ID: "table-editor"}, nodes...)
}

// SQLDatabaseRow is one database of a server.
type SQLDatabaseRow struct {
	Name, Owner, Size string
	Current           bool
	// ConnectAction, DropAction are empty when not allowed.
	ConnectAction, DropAction string
}

// SQLDatabasesView lists the databases and offers to create one.
func SQLDatabasesView(rows []SQLDatabaseRow, createAction string) elem.Node {
	body := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		actions := []elem.Node{}
		if row.Current {
			actions = append(actions, elem.Em(nil, elem.Text("this connection")))
		} else if row.ConnectAction != "" {
			actions = append(actions, elem.Button(attrs.Props{
				attrs.Type: "button", htmx.HXPost: row.ConnectAction, htmx.HXTarget: "#sql-error",
			}, elem.Text("Add connection")))
		}
		if row.DropAction != "" && !row.Current {
			actions = append(actions, elem.Button(attrs.Props{
				attrs.Type: "button", htmx.HXDelete: row.DropAction, htmx.HXTarget: "#sql-error",
				htmx.HXPrompt: "Type the database name to drop it: " + row.Name,
			}, elem.Text("Drop")))
		}
		body = append(body, elem.Tr(nil, elem.Td(nil, elem.Text(row.Name)), elem.Td(nil, elem.Text(row.Owner)), elem.Td(nil, elem.Text(row.Size)), elem.Td(nil, actions...)))
	}
	nodes := []elem.Node{
		elem.H1(nil, elem.Text("Databases")),
		elem.Div(attrs.Props{attrs.ID: "sql-error"}),
		elem.Table(nil, elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Name")), elem.Th(nil, elem.Text("Owner")), elem.Th(nil, elem.Text("Size")), elem.Th(nil))),
			elem.TBody(nil, body...)),
	}
	if createAction != "" {
		nodes = append(nodes, elem.H3(nil, elem.Text("Create database")), elem.Form(attrs.Props{
			attrs.Method: "post", attrs.Action: createAction, htmx.HXPost: createAction, htmx.HXTarget: "#sql-error",
		},
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "name", attrs.Placeholder: "database name", attrs.Required: "true", "autocomplete": "off"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create")),
		))
	}
	return elem.Div(nil, nodes...)
}

// SQLDiagram is the entity-relationship page of one schema.
type SQLDiagram struct {
	Schema string
	// SVG is trusted markup produced by the erd package, which escapes every
	// name it draws.
	SVG                string
	Tables, Relations  int
	Skipped, Foreign   int
	SVGURL, MermaidURL string
	// Focus names the single table shown with its neighbours; AllURL leaves it.
	Focus, AllURL string
	// Others link to the diagrams of the other schemas.
	Others []Link
}

// SQLDiagramView renders the diagram with its download links and notes.
func SQLDiagramView(diagram SQLDiagram) elem.Node {
	title := "Diagram of " + diagram.Schema
	if diagram.Focus != "" {
		title = "Diagram of " + diagram.Schema + "." + diagram.Focus + " and its neighbours"
	}
	info := strconv.Itoa(diagram.Tables) + " tables, " + strconv.Itoa(diagram.Relations) + " relations"
	nodes := []elem.Node{
		elem.H1(nil, elem.Text(title)),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(info+" · Click a table to open it · "),
			elem.A(attrs.Props{attrs.Href: diagram.SVGURL}, elem.Text("Download SVG")), elem.Text(" · "),
			elem.A(attrs.Props{attrs.Href: diagram.MermaidURL}, elem.Text("Download Mermaid"))),
	}
	if diagram.AllURL != "" {
		nodes = append(nodes, elem.P(nil, swapLink(diagram.AllURL, elem.Text("← Show the whole schema"))))
	}
	if len(diagram.Others) > 0 {
		links := []elem.Node{elem.Text("Other schemas: ")}
		for index, link := range diagram.Others {
			if index > 0 {
				links = append(links, elem.Text(" · "))
			}
			links = append(links, swapLink(link.URL, elem.Text(link.Label)))
		}
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, links...))
	}
	if diagram.Skipped > 0 {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(
			"Only the first "+strconv.Itoa(diagram.Tables)+" tables are drawn; "+strconv.Itoa(diagram.Skipped)+" more are left out.")))
	}
	if diagram.Foreign > 0 {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(
			strconv.Itoa(diagram.Foreign)+" foreign keys point into other schemas and are not drawn.")))
	}
	if diagram.Tables == 0 {
		nodes = append(nodes, elem.P(nil, elem.Em(nil, elem.Text("This schema has no tables."))))
	} else {
		nodes = append(nodes, elem.Div(attrs.Props{attrs.Class: "erd-scroll"}, elem.Raw(diagram.SVG)))
	}
	return elem.Div(nil, nodes...)
}

// ConsoleEntry is one line of the script library: a saved script or a past run.
type ConsoleEntry struct {
	// Label is the first line of the script; Title shows more on hover.
	Label, Title string
	// LoadURL opens the script in the console; DeleteURL removes a saved one
	// (empty for history entries).
	LoadURL, DeleteURL string
}

// ConsoleLibrary is the saved scripts and history next to the console.
type ConsoleLibrary struct {
	SaveURL, ClearURL string
	Saved, History    []ConsoleEntry
	// Message reports a refused save.
	Message string
	// OOB makes the block replace the one on the page when it arrives with
	// other content (after a run).
	OOB bool
}

func libraryList(entries []ConsoleEntry, empty string) elem.Node {
	if len(entries) == 0 {
		return elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(empty))
	}
	items := make([]elem.Node, 0, len(entries))
	for _, entry := range entries {
		// Loading a script fills the console in the panel, not the content.
		link := elem.A(attrs.Props{attrs.Href: entry.LoadURL, htmx.HXGet: entry.LoadURL, htmx.HXTarget: "#panel-body", attrs.Title: entry.Title}, elem.Text(entry.Label))
		parts := []elem.Node{link}
		if entry.DeleteURL != "" {
			parts = append(parts, elem.Button(attrs.Props{
				attrs.Type: "button", attrs.Class: "stage-btn", attrs.Title: "Delete this script",
				htmx.HXDelete: entry.DeleteURL, htmx.HXTarget: "#console-library", htmx.HXSwap: "outerHTML",
				htmx.HXConfirm: "Delete the script " + entry.Label + "?",
			}, elem.Text("✕")))
		}
		items = append(items, elem.Li(nil, parts...))
	}
	return elem.Ul(attrs.Props{attrs.Class: "sql-library"}, items...)
}

// SQLConsoleLibrary renders the save box, the saved scripts and the history.
func SQLConsoleLibrary(library ConsoleLibrary) elem.Node {
	props := attrs.Props{attrs.ID: "console-library"}
	if library.OOB {
		props[htmx.HXSwapOOB] = "true"
	}
	save := elem.Div(attrs.Props{attrs.Class: "sql-filterbar"},
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "script_name", attrs.Placeholder: "script name", attrs.Class: "sql-filter", "autocomplete": "off"}),
		elem.Button(attrs.Props{
			attrs.Type: "button", htmx.HXPost: library.SaveURL, htmx.HXInclude: "#sql-text, [name=script_name]",
			htmx.HXTarget: "#console-library", htmx.HXSwap: "outerHTML",
		}, elem.Text("Save script")),
	)
	nodes := []elem.Node{save}
	if library.Message != "" {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(library.Message)))
	}
	history := []elem.Node{elem.Summary(nil, elem.Text("History")), libraryList(library.History, "Nothing run yet.")}
	if len(library.History) > 0 {
		history = append(history, elem.Button(attrs.Props{
			attrs.Type: "button", htmx.HXDelete: library.ClearURL, htmx.HXTarget: "#console-library", htmx.HXSwap: "outerHTML",
			htmx.HXConfirm: "Forget the history of this connection?",
		}, elem.Text("Clear history")))
	}
	nodes = append(nodes,
		elem.Details(attrs.Props{"open": "true"}, elem.Summary(nil, elem.Text("Saved scripts")), libraryList(library.Saved, "No saved scripts yet.")),
		elem.Details(nil, history...),
	)
	return elem.Div(props, nodes...)
}

// SQLImportForm is the CSV import page of one table.
func SQLImportForm(action, schema, table, backURL string, storages []Choice) elem.Node {
	check := func(name, label string, checked bool) elem.Node {
		props := attrs.Props{attrs.Type: "checkbox", attrs.Name: name, attrs.Value: "on", attrs.ID: name}
		if checked {
			props[attrs.Checked] = "true"
		}
		return elem.Span(nil, elem.Input(props), elem.Label(attrs.Props{attrs.For: name}, elem.Text(label)))
	}
	form := elem.Form(attrs.Props{
		attrs.Method: "post", attrs.Action: action, "enctype": "multipart/form-data", attrs.Class: "import-form",
		htmx.HXPost: action, "hx-encoding": "multipart/form-data", htmx.HXTarget: "#import-result",
	},
		fileInput("file", ".csv,.tsv,.txt,text/csv", len(storages) == 0),
		elem.Select(attrs.Props{attrs.Name: "delimiter", attrs.Title: "Field separator"},
			elem.Option(attrs.Props{attrs.Value: ","}, elem.Text("comma ,")),
			elem.Option(attrs.Props{attrs.Value: ";"}, elem.Text("semicolon ;")),
			elem.Option(attrs.Props{attrs.Value: "tab"}, elem.Text("tab"))),
		check("empty_null", "Empty fields are NULL", true),
		check("dry_run", "Dry run (check only, then roll back)", true),
		storageSource(storages),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Import")),
	)
	return elem.Div(nil,
		elem.H1(nil, elem.Text("Import CSV into "+schema+"."+table)),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("The first line must name columns of the table; columns the file leaves out take their defaults. "+
			"Everything is inserted in one transaction: if one row is refused, nothing is imported. Start with a dry run.")),
		form,
		elem.Div(attrs.Props{attrs.ID: "import-result"}),
		elem.P(nil, swapLink(backURL, elem.Text("← Back to the table"))),
	)
}

// SQLSearchHit is one table or column found by the name search.
type SQLSearchHit struct {
	Schema, Table, Column, URL string
	View                       bool
}

// SQLSearchView lists the hits of a name search, each linking to its table.
func SQLSearchView(action, query string, hits []SQLSearchHit, truncated bool) elem.Node {
	nodes := []elem.Node{
		elem.H1(nil, elem.Text("Search")),
		elem.Form(attrs.Props{attrs.Method: "get", attrs.Action: action, htmx.HXGet: action, htmx.HXTarget: "#content", htmx.HXPushURL: "true"},
			elem.Input(attrs.Props{attrs.Type: "search", attrs.Name: "q", attrs.Value: query, attrs.Placeholder: "Part of a table or column name", "maxlength": "100", "autofocus": "true"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Search"))),
	}
	if query == "" {
		return elem.Div(nil, nodes...)
	}
	if len(hits) == 0 {
		return elem.Div(nil, append(nodes, elem.P(nil, elem.Text("No table or column name contains “"+query+"”.")))...)
	}
	rows := make([]elem.Node, 0, len(hits))
	for _, hit := range hits {
		kind := "table"
		if hit.View {
			kind = "view"
		}
		name := hit.Table
		if hit.Column != "" {
			name += "." + hit.Column
			kind = "column"
		}
		rows = append(rows, elem.Tr(nil,
			elem.Td(nil, swapLink(hit.URL, elem.Text(name))),
			elem.Td(nil, elem.Text(hit.Schema)),
			elem.Td(nil, elem.Text(kind))))
	}
	nodes = append(nodes, elem.Table(attrs.Props{attrs.Class: "grid"},
		elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Name")), elem.Th(nil, elem.Text("Schema")), elem.Th(nil, elem.Text("Kind")))),
		elem.TBody(nil, rows...)))
	if truncated {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("More matches exist; refine the search.")))
	}
	return elem.Div(nil, nodes...)
}

// SQLDiffForm is the state of the schema comparison page.
type SQLDiffForm struct {
	Action string
	// Left names the connection the comparison starts from.
	Left, LeftSchema, RightSchema, Right string
	Targets                              []Link // Label = name, URL = connection id
	// Ran is set once a comparison was made; Changes may still be empty.
	Ran     bool
	Changes []SQLDiffRow
	// Notes are warnings such as a truncated schema.
	Notes []string
}

// SQLDiffRow is one difference.
type SQLDiffRow struct {
	Kind, Table, Column, Detail, URL string
}

// SQLDiffView renders the comparison form and its result.
func SQLDiffView(form SQLDiffForm) elem.Node {
	options := make([]elem.Node, 0, len(form.Targets))
	for _, target := range form.Targets {
		props := attrs.Props{attrs.Value: target.URL}
		if target.URL == form.Right {
			props[attrs.Selected] = "true"
		}
		options = append(options, elem.Option(props, elem.Text(target.Label)))
	}
	nodes := []elem.Node{
		elem.H1(nil, elem.Text("Compare schemas")),
		elem.Form(attrs.Props{attrs.Method: "get", attrs.Action: form.Action, htmx.HXGet: form.Action, htmx.HXTarget: "#content", htmx.HXPushURL: "true", attrs.Class: "sql-diff-form"},
			elem.Label(nil, elem.Text(form.Left+" schema "),
				elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "schema", attrs.Value: form.LeftSchema, "maxlength": "100", "required": "true"})),
			elem.Label(nil, elem.Text(" with "), elem.Select(attrs.Props{attrs.Name: "to"}, options...)),
			elem.Label(nil, elem.Text(" schema "),
				elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "to_schema", attrs.Value: form.RightSchema, "maxlength": "100", "required": "true"})),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Compare"))),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Base tables only. Columns, types, nullability, defaults, primary keys and foreign keys are compared by name; types are compared as text, so two engines differ by notation.")),
	}
	for _, note := range form.Notes {
		nodes = append(nodes, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(note)))
	}
	if form.Ran {
		if len(form.Changes) == 0 {
			nodes = append(nodes, elem.P(nil, elem.Text("No differences.")))
		} else {
			rows := make([]elem.Node, 0, len(form.Changes))
			for _, change := range form.Changes {
				table := elem.Node(elem.Text(change.Table))
				if change.URL != "" {
					table = swapLink(change.URL, elem.Text(change.Table))
				}
				rows = append(rows, elem.Tr(nil, elem.Td(nil, elem.Text(change.Kind)), elem.Td(nil, table),
					elem.Td(nil, elem.Text(change.Column)), elem.Td(nil, elem.Text(change.Detail))))
			}
			nodes = append(nodes, elem.Table(attrs.Props{attrs.Class: "grid"},
				elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Difference")), elem.Th(nil, elem.Text("Table")), elem.Th(nil, elem.Text("Column")), elem.Th(nil, elem.Text("Detail")))),
				elem.TBody(nil, rows...)))
		}
	}
	return elem.Div(nil, nodes...)
}

// SQLBulkCell is one cell of the page editor.
type SQLBulkCell struct {
	Name, Value string
	Null        bool
	Nullable    bool
	// ReadOnly cells (keys, binary or multi-line values) are shown as text.
	ReadOnly bool
}

// SQLBulkRow is one row of the page editor; Key is in primary key order.
type SQLBulkRow struct {
	Key      []SQLBulkKey
	Cells    []SQLBulkCell
	NoDelete bool
}

// SQLBulkKey is one primary key column of a row.
type SQLBulkKey struct{ Column, Value string }

// SQLBulkForm edits many rows of the current page and saves them together.
type SQLBulkForm struct {
	Heading, Action, Ret, BackURL string
	Columns                       []string
	Rows                          []SQLBulkRow
	AllowDelete                   bool
}

// SQLBulkFormView renders the page editor. Field names are k<row>:<column>
// (key), v (value), z (set NULL), o (value as loaded), p (was NULL as loaded)
// and x<row> (delete).
func SQLBulkFormView(form SQLBulkForm) elem.Node {
	head := []elem.Node{}
	if form.AllowDelete {
		head = append(head, elem.Th(nil, elem.Text("Delete")))
	}
	for _, name := range form.Columns {
		head = append(head, elem.Th(nil, elem.Text(name)))
	}
	rows := make([]elem.Node, 0, len(form.Rows))
	for index, row := range form.Rows {
		n := strconv.Itoa(index)
		cells := []elem.Node{}
		if form.AllowDelete {
			if len(row.Key) == 0 {
				cells = append(cells, elem.Td(nil))
			} else {
				cells = append(cells, elem.Td(nil, elem.Input(attrs.Props{attrs.Type: "checkbox", attrs.Name: "x" + n, attrs.Value: "on", "aria-label": "Delete row " + n})))
			}
		}
		hidden := make([]elem.Node, 0, len(row.Key))
		for _, key := range row.Key {
			hidden = append(hidden, elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "k" + n + ":" + key.Column, attrs.Value: key.Value}))
		}
		for position, cell := range row.Cells {
			var content []elem.Node
			switch {
			case cell.ReadOnly:
				text := cell.Value
				if cell.Null {
					text = "NULL"
				}
				content = append(content, elem.Text(text))
			default:
				input := attrs.Props{attrs.Type: "text", attrs.Name: "v" + n + ":" + cell.Name, attrs.Value: cell.Value, "aria-label": cell.Name + " of row " + n}
				if cell.Null {
					input[attrs.Placeholder] = "NULL"
				}
				content = append(content,
					elem.Input(input),
					elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "o" + n + ":" + cell.Name, attrs.Value: cell.Value}))
				if cell.Null {
					content = append(content, elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "p" + n + ":" + cell.Name, attrs.Value: "1"}))
				}
				if cell.Nullable {
					check := attrs.Props{attrs.Type: "checkbox", attrs.Name: "z" + n + ":" + cell.Name, attrs.Value: "on", attrs.Title: "Set NULL"}
					if cell.Null {
						check[attrs.Checked] = "true"
					}
					content = append(content, elem.Input(check), elem.Small(nil, elem.Text("NULL")))
				}
			}
			if position == 0 {
				content = append(content, hidden...)
			}
			cells = append(cells, elem.Td(nil, content...))
		}
		rows = append(rows, elem.Tr(nil, cells...))
	}
	return elem.Div(nil,
		elem.H1(nil, elem.Text(form.Heading)),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Change values, tick NULL or Delete, then save. All changes are applied together or not at all. Primary keys, binary and multi-line values are not editable here.")),
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: form.Action, htmx.HXPost: form.Action, htmx.HXTarget: "#content", attrs.Class: "sql-bulk"},
			elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "ret", attrs.Value: form.Ret}),
			elem.Div(attrs.Props{attrs.Class: "grid-wrap"},
				elem.Table(attrs.Props{attrs.Class: "grid"}, elem.THead(nil, elem.Tr(nil, head...)), elem.TBody(nil, rows...))),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save all changes")), elem.Text(" "),
			swapLink(form.BackURL, elem.Text("Cancel"))),
	)
}
