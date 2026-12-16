package ui

import (
	"strconv"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// Link is a labelled URL.
type Link struct {
	Label, URL string
	// Icon names a symbol of the icon sprite; empty for none.
	Icon string
	// Page marks a link to a page outside the workspace: it loads the whole
	// document instead of swapping #content.
	Page bool
	// SaveURL, when set, is the page that saves what the link downloads into
	// a storage connection.
	SaveURL string
}

// PlainBreadcrumbs is Breadcrumbs for pages outside the workspace, whose
// links load whole pages.
func PlainBreadcrumbs(links ...Link) elem.Node {
	items := make([]elem.Node, 0, 2*len(links))
	for index, link := range links {
		if index > 0 {
			items = append(items, elem.Text(" / "))
		}
		items = append(items, elem.A(attrs.Props{attrs.Href: link.URL}, elem.Text(link.Label)))
	}
	return elem.Div(attrs.Props{attrs.Class: "breadcrumbs"}, items...)
}

// Breadcrumbs renders the path from the connection list to the current page.
func Breadcrumbs(links ...Link) elem.Node {
	items := make([]elem.Node, 0, 2*len(links))
	for index, link := range links {
		if index > 0 {
			items = append(items, elem.Text(" / "))
		}
		if link.Page {
			items = append(items, elem.A(attrs.Props{attrs.Href: link.URL}, elem.Text(link.Label)))
		} else {
			items = append(items, swapLink(link.URL, elem.Text(link.Label)))
		}
	}
	return elem.Div(attrs.Props{attrs.Class: "breadcrumbs"}, items...)
}

// linkContent is a link's label with its icon in front.
func linkContent(link Link) []elem.Node {
	if link.Icon == "" {
		return []elem.Node{elem.Text(link.Label)}
	}
	return Labeled(link.Icon, link.Label)
}

func linkList(title string, links []Link, empty string) elem.Node {
	if len(links) == 0 {
		return elem.Div(nil, elem.H1(nil, elem.Text(title)), elem.P(nil, elem.Text(empty)))
	}
	items := make([]elem.Node, 0, len(links))
	for _, link := range links {
		items = append(items, elem.Li(nil, swapLink(link.URL, linkContent(link)...)))
	}
	return elem.Div(nil, elem.H1(nil, elem.Text(title)), elem.Ul(nil, items...))
}

// DatabaseList renders the databases of a connection.
func DatabaseList(connection string, crumbs elem.Node, databases []Link, extra ...elem.Node) elem.Node {
	return elem.Div(nil, append([]elem.Node{crumbs, linkList("Databases of "+connection, databases, "No databases.")}, extra...)...)
}

// CollectionList renders the collections of a database.
func CollectionList(database string, crumbs elem.Node, collections []Link, extra ...elem.Node) elem.Node {
	return elem.Div(nil, append([]elem.Node{crumbs, linkList("Viewing Database: "+database, collections, "No collections.")}, extra...)...)
}

// Form holds the search form's values.
type Form struct {
	Key, Value, Type, Query, Projection, Order string
	Aggregate                                  bool
	// Sort carries the active sort as hidden fields so searching keeps it.
	Sort map[string]int
}

// Row is one document: an id for the DOM and one cell per column.
type Row struct {
	ID    string
	Cells []string
	// Href opens the document; empty when it has no usable _id.
	Href string
}

// CollectionPage is everything the collection view displays.
type CollectionPage struct {
	Crumbs elem.Node
	Name   string
	// URL is the collection's own URL without a query string.
	URL     string
	Form    Form
	Columns []string
	Rows    []Row
	// SortDir maps a column to 1 or -1 when it is the sort column.
	SortDir map[string]int
	// SortURL returns the URL that toggles sorting on a column.
	SortURL          func(column string) string
	Count, Skip      int64
	Limit            int64
	PrevURL, NextURL string
	Error            string
	// AddAction is the URL that creates a document; empty hides the form.
	AddAction string
	// Exports are download links for the current selection.
	Exports []Link
	// SnippetURL opens the search as code; empty hides the link.
	SnippetURL string
	// PipelineURL opens the aggregation designer; empty hides the link.
	PipelineURL string
	// Manage holds rename/drop/copy/index controls; nil hides them.
	Manage elem.Node
	// ActionLabel is "Edit" or "View" depending on read-only mode.
	ActionLabel string
	// Table selects the table view; the default is the document view.
	Table bool
	// Docs holds the documents of the page for the document view.
	Docs []DocCard
	// DocumentsURL and TableURL switch between the two views.
	DocumentsURL, TableURL string
}

var searchTypes = []struct{ Value, Label string }{
	{"S", "String"}, {"N", "Number"}, {"O", "ObjectId"}, {"R", "Regex"}, {"U", "UUID"}, {"J", "JSON"},
}

// Collection renders the complete collection view.
func Collection(page CollectionPage) elem.Node {
	return elem.Div(nil,
		page.Crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, elem.Text("Viewing Collection: "+page.Name)),
		addForm(page),
		exportLinks(page),
		Results(page),
		manageNode(page),
	)
}

// CollectionSearch is the search form of a collection. It lives in the query
// panel and fills #results of the collection page.
func CollectionSearch(page CollectionPage) elem.Node { return searchForm(page) }

func searchForm(page CollectionPage) elem.Node {
	form := page.Form
	options := make([]elem.Node, 0, len(searchTypes))
	for _, searchType := range searchTypes {
		props := attrs.Props{attrs.Value: searchType.Value}
		if searchType.Value == form.Type {
			props[attrs.Selected] = "true"
		}
		options = append(options, elem.Option(props, elem.Text(searchType.Label)))
	}
	aggregate := attrs.Props{attrs.Type: "checkbox", attrs.Name: "runAggregate", attrs.Value: "on", attrs.ID: "runAggregate"}
	if form.Aggregate {
		aggregate[attrs.Checked] = "true"
	}
	children := []elem.Node{
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "key", attrs.Value: form.Key, attrs.Placeholder: "key"}),
		elem.Select(attrs.Props{attrs.Name: "type"}, options...),
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "value", attrs.Value: form.Value, attrs.Placeholder: "value"}),
		elem.Br(nil),
		elem.Textarea(attrs.Props{attrs.Name: "query", attrs.Placeholder: "{field: value}  or  [{$match: {...}}] with Aggregate", attrs.Rows: "3"}, elem.Text(form.Query)),
		elem.Br(nil),
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "projection", attrs.Value: form.Projection, attrs.Placeholder: "projection {field: 1}"}),
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "order", attrs.Value: form.Order, attrs.Placeholder: "sort {field: -1}"}),
		elem.Input(aggregate),
		elem.Label(attrs.Props{attrs.For: "runAggregate"}, elem.Text("Aggregate")),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Find")),
	}
	if page.Table {
		children = append(children, elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "view", attrs.Value: "table"}))
	}
	for column, direction := range form.Sort {
		children = append(children, elem.Input(attrs.Props{
			attrs.Type: "hidden", attrs.Name: "sort[" + column + "]", attrs.Value: strconv.Itoa(direction),
		}))
	}
	return elem.Form(attrs.Props{
		attrs.Method:   "get",
		attrs.Action:   page.URL,
		htmx.HXGet:     page.URL,
		htmx.HXTarget:  "#results",
		htmx.HXPushURL: "true",
	}, children...)
}

// Results renders the part of the collection view htmx replaces on search,
// sorting and paging.
func Results(page CollectionPage) elem.Node {
	children := []elem.Node{}
	if page.Error != "" {
		children = append(children, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(page.Error)))
	} else {
		children = append(children,
			elem.Div(attrs.Props{attrs.Class: "viewbar"},
				elem.Span(nil, elem.Text(strconv.FormatInt(page.Count, 10)+" documents"+rangeText(page))),
				viewSwitch(page)),
			resultBody(page),
			pager(page),
		)
	}
	return elem.Div(attrs.Props{attrs.ID: "results"}, children...)
}

func viewSwitch(page CollectionPage) elem.Node {
	link := func(label, url string, active bool) elem.Node {
		props := attrs.Props{attrs.Href: url, htmx.HXGet: url, htmx.HXTarget: "#results", htmx.HXPushURL: "true"}
		if active {
			props[attrs.Class] = "active"
			props["aria-current"] = "true"
		}
		return elem.A(props, elem.Text(label))
	}
	return elem.Span(attrs.Props{attrs.Class: "viewswitch"},
		link("Documents", page.DocumentsURL, !page.Table), link("Table", page.TableURL, page.Table))
}

func resultBody(page CollectionPage) elem.Node {
	if page.Table {
		return table(page)
	}
	cards := make([]elem.Node, 0, len(page.Docs))
	for _, doc := range page.Docs {
		children := []elem.Node{doc.Body}
		if doc.Href != "" {
			children = append(children, elem.A(attrs.Props{attrs.Href: doc.Href, attrs.Class: "mdoc-edit", htmx.HXGet: doc.Href, htmx.HXTarget: "#content", htmx.HXPushURL: "true"}, elem.Text(page.ActionLabel)))
		}
		cards = append(cards, elem.Div(attrs.Props{attrs.ID: doc.ID, attrs.Class: "mcard"}, children...))
	}
	return elem.Div(attrs.Props{attrs.Class: "mcards"}, cards...)
}

func rangeText(page CollectionPage) string {
	shown := max(len(page.Rows), len(page.Docs))
	if shown == 0 {
		return ""
	}
	return ", showing " + strconv.FormatInt(page.Skip+1, 10) + "–" + strconv.FormatInt(page.Skip+int64(shown), 10)
}

func table(page CollectionPage) elem.Node {
	headers := make([]elem.Node, 0, len(page.Columns))
	for _, column := range page.Columns {
		url := page.SortURL(column)
		props := attrs.Props{"data-column": column}
		label := column
		if direction, ok := page.SortDir[column]; ok {
			props["data-direction"] = strconv.Itoa(direction)
			if direction > 0 {
				label += " ▲"
			} else {
				label += " ▼"
			}
		}
		headers = append(headers, elem.Th(props, elem.A(attrs.Props{
			attrs.Href: url, htmx.HXGet: url, htmx.HXTarget: "#results", htmx.HXPushURL: "true",
		}, elem.Text(label))))
	}
	if len(page.Rows) > 0 && page.Rows[0].Href != "" {
		headers = append(headers, elem.Th(nil))
	}
	rows := make([]elem.Node, 0, len(page.Rows))
	for _, row := range page.Rows {
		cells := make([]elem.Node, 0, len(row.Cells))
		for _, cell := range row.Cells {
			cells = append(cells, elem.Td(attrs.Props{attrs.Class: "tableContent"}, elem.Text(cell)))
		}
		if row.Href != "" {
			cells = append(cells, elem.Td(nil, swapLink(row.Href, elem.Text(page.ActionLabel))))
		}
		rows = append(rows, elem.Tr(attrs.Props{attrs.ID: row.ID}, cells...))
	}
	return elem.Table(nil, elem.THead(nil, elem.Tr(nil, headers...)), elem.TBody(nil, rows...))
}

func pager(page CollectionPage) elem.Node {
	children := []elem.Node{}
	for _, link := range []Link{{Label: "← Previous", URL: page.PrevURL}, {Label: "Next →", URL: page.NextURL}} {
		if link.URL == "" {
			continue
		}
		children = append(children, elem.A(attrs.Props{
			attrs.Href: link.URL, htmx.HXGet: link.URL, htmx.HXTarget: "#results", htmx.HXPushURL: "true",
		}, elem.Text(link.Label)), elem.Text(" "))
	}
	return elem.Div(attrs.Props{attrs.Class: "pager"}, children...)
}

func addForm(page CollectionPage) elem.Node {
	if page.AddAction == "" {
		return elem.Div(nil)
	}
	return elem.Details(nil,
		elem.Summary(nil, elem.Text("Add document")),
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: page.AddAction, htmx.HXPost: page.AddAction, htmx.HXTarget: "#add-error"},
			elem.Textarea(attrs.Props{attrs.Name: "document", attrs.Rows: "8", attrs.Spellcheck: "false"}, elem.Text("{\n  \n}")),
			elem.Br(nil),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save")),
			elem.Div(attrs.Props{attrs.ID: "add-error"}),
		),
	)
}

// DocumentPage is the single-document editor.
type DocumentPage struct {
	Crumbs elem.Node
	Title  string
	Text   string
	Format string
	// Revision identifies the loaded document; saving fails if it changed.
	Revision string
	// Action is the URL for saving (PUT) and deleting (DELETE).
	Action  string
	BackURL string
	// ReadOnly shows the text without save/delete controls.
	ReadOnly bool
	// CanDelete shows the delete button.
	CanDelete bool
	// Notice explains why the document is read-only, if it is.
	Notice string
}

// Document renders the editor for one document.
func Document(page DocumentPage) elem.Node {
	area := attrs.Props{attrs.Name: "document", attrs.Rows: "30", attrs.Spellcheck: "false", attrs.Style: "width:100%;font-family:monospace"}
	if page.ReadOnly {
		area[attrs.Readonly] = "true"
	}
	children := []elem.Node{
		elem.Textarea(area, elem.Text(page.Text)),
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "format", attrs.Value: page.Format}),
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "revision", attrs.Value: page.Revision}),
		elem.Br(nil),
	}
	formProps := attrs.Props{attrs.Method: "post", attrs.Action: page.Action}
	if !page.ReadOnly {
		formProps[htmx.HXPut] = page.Action
		formProps[htmx.HXTarget] = "#doc-error"
		children = append(children, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save")))
		if page.CanDelete {
			children = append(children, elem.Button(attrs.Props{
				attrs.Type: "button", htmx.HXDelete: page.Action, htmx.HXTarget: "#doc-error",
				htmx.HXConfirm: "Delete this document?",
			}, elem.Text("Delete")))
		}
	}
	children = append(children,
		swapLink(page.BackURL, elem.Text("Back")),
		elem.Div(attrs.Props{attrs.ID: "doc-error"}),
	)
	content := []elem.Node{page.Crumbs, elem.H1(nil, elem.Text(page.Title))}
	if page.Notice != "" {
		content = append(content, elem.P(nil, elem.Text(page.Notice)))
	}
	return elem.Div(nil, append(content, elem.Form(formProps, children...))...)
}

// FormError renders an error into the target of a failed htmx form request.
func FormError(message string) elem.Node {
	return elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(message))
}

func manageNode(page CollectionPage) elem.Node {
	if page.Manage == nil {
		return elem.Div(nil)
	}
	return page.Manage
}

func exportLinks(page CollectionPage) elem.Node {
	if len(page.Exports) == 0 {
		return elem.Div(nil)
	}
	children := []elem.Node{}
	if page.SnippetURL != "" {
		children = append(children, swapLink(page.SnippetURL, Icon("code"), elem.Text(" Code")), elem.Text(" · "))
	}
	if page.PipelineURL != "" {
		children = append(children, swapLink(page.PipelineURL, Icon("pipeline"), elem.Text(" Pipeline designer")), elem.Text(" · "))
	}
	children = append(children, elem.Text("Export: "))
	for index, link := range page.Exports {
		if index > 0 {
			children = append(children, elem.Text(" · "))
		}
		children = append(children, elem.A(attrs.Props{attrs.Href: link.URL, attrs.Download: ""}, elem.Text(link.Label)))
		children = append(children, saveLink(link)...)
	}
	return elem.Div(attrs.Props{attrs.Class: "exports"}, children...)
}

// SnippetLanguage is one language tab of the code snippet page.
type SnippetLanguage struct {
	Label, URL string
	Active     bool
}

// SnippetView shows generated code with a tab per language. Links are plain,
// so the page also works without htmx; htmx boosts them like any other link.
func SnippetView(title string, languages []SnippetLanguage, code, backURL string) elem.Node {
	tabs := make([]elem.Node, 0, len(languages))
	for _, language := range languages {
		props := attrs.Props{attrs.Href: language.URL, attrs.Class: "sql-tab", htmx.HXGet: language.URL, htmx.HXTarget: "#content", htmx.HXPushURL: "true"}
		if language.Active {
			props[attrs.Class] = "sql-tab active"
		}
		tabs = append(tabs, elem.A(props, elem.Text(language.Label)))
	}
	return elem.Div(attrs.Props{attrs.Class: "snippet"},
		elem.H1(nil, elem.Text(title)),
		elem.Div(attrs.Props{attrs.Class: "sql-tabs"}, tabs...),
		elem.Pre(attrs.Props{attrs.Class: "sql-ddl"}, elem.Code(nil, elem.Text(code))),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("The program reads its connection settings from environment variables; no credentials are included."), elem.Text(" "),
			swapLink(backURL, elem.Text("← Back"))),
	)
}

// saveLink is the small "save to storage" link behind an export link.
func saveLink(link Link) []elem.Node {
	if link.SaveURL == "" {
		return nil
	}
	return []elem.Node{elem.Text(" "), swapLink(link.SaveURL, elem.Span(attrs.Props{attrs.Title: "Save to S3 or SFTP storage…", attrs.Class: "save-link"}, elem.Text("⇪")))}
}
