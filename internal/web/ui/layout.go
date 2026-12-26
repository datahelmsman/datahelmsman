package ui

import (
	"encoding/json"
	"net/url"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

const htmxConfig = `{"allowScriptTags":false,"responseHandling":[{"code":"204","swap":false},{"code":"[23]..","swap":true},{"code":"[45]..","swap":true,"error":true}]}`

// Nav describes the signed-in user for the navigation bar; nil shows only the
// product name.
type Nav struct {
	Email string
	Admin bool
	// LogoutAction is the URL a POST to which ends the session.
	LogoutAction string
	// Single hides account, sign-out and admin entries (desktop edition).
	Single bool
}

func navBar(baseURL, csrfToken string, nav *Nav) elem.Node {
	children := []elem.Node{elem.A(attrs.Props{attrs.Href: baseURL, attrs.Class: "brand"}, elem.Text("DataHelmsman"))}
	if nav == nil {
		return elem.Nav(nil, append(children, elem.Span(attrs.Props{attrs.Class: "spacer"}), themeToggle())...)
	}
	items := []elem.Node{
		elem.A(attrs.Props{attrs.Href: baseURL}, elem.Text("Connections")),
		elem.A(attrs.Props{attrs.Href: baseURL + "tasks"}, elem.Text("Tasks")),
		menuHeading("View"),
		elem.Button(attrs.Props{attrs.Type: "button", "data-toggle": "explorer"}, elem.Text("Show/hide explorer")),
		elem.Button(attrs.Props{attrs.Type: "button", "data-toggle": "panel"}, elem.Text("Show/hide query panel (Ctrl+`)")),
		elem.Button(attrs.Props{attrs.Type: "button", "data-pane-action": "split"}, elem.Text("Split right")),
		elem.Button(attrs.Props{attrs.Type: "button", "data-pane-action": "close"}, elem.Text("Close pane")),
		menuHeading("Theme"),
	}
	for _, t := range []struct{ value, label string }{{"auto", "System"}, {"dark", "Dark (Macchiato)"}, {"light", "Light (Latte)"}} {
		items = append(items, elem.Button(attrs.Props{attrs.Type: "button", "data-theme-set": t.value}, elem.Text(t.label)))
	}
	if nav.Admin && !nav.Single {
		items = append(items, menuHeading("Admin"),
			elem.A(attrs.Props{attrs.Href: baseURL + "admin/users"}, elem.Text("Users")),
			elem.A(attrs.Props{attrs.Href: baseURL + "admin/connections"}, elem.Text("All connections")))
	}
	children = []elem.Node{menu("DataHelmsman", items...), elem.Span(attrs.Props{attrs.Class: "spacer"})}
	if !nav.Single {
		children = append(children,
			elem.A(attrs.Props{attrs.Href: baseURL + "account"}, elem.Text(nav.Email)),
			elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: nav.LogoutAction},
				elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "_csrf", attrs.Value: csrfToken}),
				elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Sign out"))))
	}
	return elem.Nav(nil, children...)
}

// menu is a dropdown that works without scripts; shell.js closes it when the
// user clicks elsewhere.
func menu(label string, items ...elem.Node) elem.Node {
	return elem.Details(attrs.Props{attrs.Class: "menu"},
		elem.Summary(nil, elem.Text(label)),
		elem.Div(attrs.Props{attrs.Class: "menu-items"}, items...))
}

func menuHeading(label string) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "menu-heading"}, elem.Text(label))
}

// themeToggle cycles auto, dark and light; theme.js does the work.
func themeToggle() elem.Node {
	return elem.Button(attrs.Props{attrs.Type: "button", attrs.Class: "theme-toggle", "data-theme-toggle": "true", attrs.Title: "Switch between system, dark (Macchiato) and light (Latte)"}, elem.Text("Theme: auto"))
}

// Page wraps content in the full HTML document. Every htmx request made from
// the page carries the CSRF token via hx-headers on the body.
func Page(baseURL, title, csrfToken string, nav *Nav, content elem.Node) *elem.Element {
	return document(baseURL, title, csrfToken, "plain-page", Sprite(), navBar(baseURL, csrfToken, nav), elem.Main(nil, content))
}

// document is the HTML skeleton shared by plain pages and the workspace.
func document(baseURL, title, csrfToken, bodyClass string, body ...elem.Node) *elem.Element {
	headers, _ := json.Marshal(map[string]string{"X-CSRF-Token": csrfToken})
	return elem.Html(attrs.Props{attrs.Lang: "en"},
		elem.Head(nil,
			elem.Meta(attrs.Props{attrs.Charset: "utf-8"}),
			elem.Meta(attrs.Props{attrs.Name: "viewport", attrs.Content: "width=device-width, initial-scale=1"}),
			elem.Title(nil, elem.Text(title+" · DataHelmsman")),
			// htmx ignores 4xx/5xx responses by default; swap them so error
			// messages from the server reach the page.
			elem.Meta(attrs.Props{attrs.Name: "htmx-config", attrs.Content: htmxConfig}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/theme.js"}),
			elem.Link(attrs.Props{attrs.Rel: "stylesheet", attrs.Href: baseURL + "static/app.css"}),
			elem.Link(attrs.Props{attrs.Rel: "icon", attrs.Type: "image/svg+xml", attrs.Href: baseURL + "static/favicon.svg"}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/htmx.min.js"}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/passkey.js", "defer": "true"}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/panes.js", "defer": "true"}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/shell.js", "defer": "true"}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/tabs.js", "defer": "true"}),
			// Completion listens on the document, so it is loaded once, not per page.
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/complete.js", "defer": "true"}),
		),
		elem.Body(attrs.Props{htmx.HXHeaders: string(headers), attrs.Class: bodyClass}, body...),
	)
}

// ConnectionRow is one connection as displayed in the list.
type ConnectionRow struct {
	ID, Name string
	// Via is "user@host" of the SSH jump host, empty without a tunnel.
	Via string
	// Kind is the engine, for example "postgres".
	Kind     string
	URI      string // already redacted
	ReadOnly bool
	Shared   bool
	// Agent is the access level of agents, empty for none.
	Agent string
	// Fixed connections come from the environment and cannot be changed.
	Fixed bool
	// Mine is true for connections the viewer owns; Owner is the owner's
	// email otherwise.
	Mine  bool
	Owner string
	// EditURL and DeleteAction are empty when the action is not allowed.
	EditURL, DeleteAction string
	// DeleteFileAction deletes a SQLite database file together with the
	// connection; empty when not allowed.
	DeleteFileAction string
}

func connectionItem(baseURL string, row ConnectionRow, withLink bool) elem.Node {
	status := "status-" + row.ID
	note := ""
	if row.Kind != "" {
		note += " [" + row.Kind + "]"
	}
	if row.Via != "" {
		note += " [via ssh " + row.Via + "]"
	}
	if row.ReadOnly {
		note += " [read-only]"
	}
	if row.Agent != "" {
		note += " [agents: " + row.Agent + "]"
	}
	if row.Shared {
		note += " [shared]"
	}
	if row.Fixed {
		note += " [environment]"
	}
	if !row.Mine && row.Owner != "" {
		note += " (by " + row.Owner + ")"
	}
	name := elem.Node(elem.Strong(nil, elem.Text(row.Name)))
	if withLink {
		name = elem.A(attrs.Props{attrs.Href: baseURL + "c/" + url.PathEscape(row.ID) + "/"}, elem.Text(row.Name))
	}
	children := []elem.Node{name, elem.Text(" " + row.URI + note + " ")}
	if withLink {
		children = append(children,
			elem.Button(attrs.Props{
				htmx.HXPost:   baseURL + "c/" + url.PathEscape(row.ID) + "/ping",
				htmx.HXTarget: "#" + status,
				htmx.HXSwap:   "innerHTML",
			}, elem.Text("Ping")),
			elem.Span(attrs.Props{attrs.ID: status}),
		)
	}
	if row.EditURL != "" {
		children = append(children, elem.Text(" "), elem.A(attrs.Props{attrs.Href: row.EditURL}, elem.Text("Edit")))
	}
	if row.DeleteAction != "" {
		children = append(children, elem.Text(" "), DropButton(row.DeleteAction, "Remove", "Remove connection "+row.Name+"? The server itself is not touched."))
	}
	if row.DeleteFileAction != "" {
		children = append(children, elem.Text(" "), DropButton(row.DeleteFileAction, "Delete file", "Delete the database file of "+row.Name+" and its data? This cannot be undone."))
	}
	return elem.Li(nil, children...)
}

// Connections renders the connection list with an htmx-driven ping button.
// addAction is the URL that saves a new connection; empty hides the form.
// desktop offers folders of this machine as a kind, agents the setting for what
// agents may do.
func Connections(baseURL string, rows []ConnectionRow, addAction string, desktop, agents bool) elem.Node {
	items := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		items = append(items, connectionItem(baseURL, row, true))
	}
	page := []elem.Node{elem.H1(nil, elem.Text("Connections")), ErrorSlot()}
	if len(items) == 0 {
		page = append(page, elem.P(nil, elem.Text("No connections yet. Add your first one below.")))
	} else {
		page = append(page, elem.Ul(nil, items...))
	}
	if addAction != "" {
		page = append(page, elem.H2(nil, elem.Text("Add connection")), ConnectionForm("post", addAction, "", "", false, false, "", SSHForm{}, desktop, agents))
	}
	return elem.Div(nil, page...)
}

// AdminConnections lists every connection with its owner so an admin can
// remove them. Admins manage but do not use other users' private connections.
func AdminConnections(rows []ConnectionRow) elem.Node {
	items := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		items = append(items, connectionItem("", row, false))
	}
	return elem.Div(nil, elem.H1(nil, elem.Text("All connections")), ErrorSlot(), elem.Ul(nil, items...))
}

// ConnectionForm adds (name empty) or edits a connection. When editing, the
// stored URI is never shown; leaving the field empty keeps it.
func ConnectionForm(method, action, name, kind string, readOnly, shared bool, agent string, ssh SSHForm, desktop, agents bool) elem.Node {
	editing := name != ""
	nameProps := attrs.Props{attrs.Type: "text", attrs.Name: "name", attrs.Placeholder: "name", attrs.Required: "true"}
	uriProps := attrs.Props{attrs.Type: "text", attrs.Name: "uri", attrs.Placeholder: "mongodb://user:password@host:27017/?authSource=admin", attrs.Size: "60", "autocomplete": "off", attrs.ID: "uri"}
	if editing {
		nameProps[attrs.Value] = name
		nameProps["readonly"] = "true"
		uriProps[attrs.Placeholder] = "new URI (leave empty to keep the current one)"
	} else {
		uriProps[attrs.Required] = "true"
	}
	checkbox := func(name, label string, checked bool) []elem.Node {
		props := attrs.Props{attrs.Type: "checkbox", attrs.Name: name, attrs.Value: "on", attrs.ID: name}
		if checked {
			props[attrs.Checked] = "true"
		}
		return []elem.Node{elem.Input(props), elem.Label(attrs.Props{attrs.For: name}, elem.Text(label))}
	}
	children := []elem.Node{kindSelect(editing, kind, desktop), elem.Input(nameProps), elem.Input(uriProps), elem.Span(attrs.Props{attrs.Class: "hint", attrs.ID: "uri-hint"})}
	children = append(children, checkbox("read_only", "Read-only", readOnly)...)
	children = append(children, checkbox("shared", "Share with all users", shared)...)
	if agents {
		children = append(children, agentSelect(agent)...)
	}
	if !editing {
		children = append(children, checkbox("create", "SQLite: create the file if it does not exist yet", false)...)
	}
	children = append(children, sshSection(ssh, editing), elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save")))
	return actionForm(method, action, children...)
}

// agentSelect sets what agents may do with the connection through MCP.
func agentSelect(level string) []elem.Node {
	option := func(value, label string) elem.Node {
		props := attrs.Props{attrs.Value: value}
		if value == level {
			props[attrs.Selected] = "true"
		}
		return elem.Option(props, elem.Text(label))
	}
	return []elem.Node{
		elem.Label(attrs.Props{attrs.For: "agent"}, elem.Text("Agents (MCP)")),
		elem.Select(attrs.Props{attrs.Name: "agent", attrs.ID: "agent"},
			option("", "no access"), option("read", "may read"), option("write", "may read and change")),
	}
}

// PingResult renders the fragment returned by the ping action.
// Details are logged server-side, never shown, since errors may name hosts.
func PingResult(err error) elem.Node {
	if err != nil {
		return elem.Text("unreachable")
	}
	return elem.Text("ok")
}

// kindHints tell the user what the location field expects per kind.
var kindHints = []struct{ Kind, Label, Placeholder string }{
	{"mongo", "MongoDB", "mongodb://user:password@host:27017/?authSource=admin"},
	{"postgres", "PostgreSQL", "postgres://user:password@host:5432/dbname?sslmode=disable"},
	{"mysql", "MySQL", "mysql://user:password@host:3306/dbname"},
	{"mariadb", "MariaDB", "mariadb://user:password@host:3306/dbname"},
	{"mssql", "SQL Server", "sqlserver://user:password@host:1433?database=dbname&encrypt=true"},
	{"libsql", "libSQL / Turso", "libsql://:authToken@host:8080?tls=false (token optional)"},
	{"firebird", "Firebird", "firebird://SYSDBA:password@host:3050/path/to/database.fdb"},
	{"oracle", "Oracle", "oracle://user:password@host:1521/SERVICE_NAME"},
	{"exasol", "Exasol", "exasol://user:password@host:8563/schema?skip_verify=true (no SSH tunnel)"},
	{"h2", "H2 (PostgreSQL server mode)", "postgres://sa:password@host:5435/dbname?sslmode=disable (start H2 with -pg)"},
	{"questdb", "QuestDB", "postgres://user:quest@host:8812/qdb?sslmode=disable"},
	{"clickhouse", "ClickHouse", "clickhouse://user:password@host:9000/database?secure=true"},
	{"couchbase", "Couchbase (self-hosted)", "couchbase://user:password@host:8093 (query service; tls=true uses 18093)"},
	{"cassandra", "Cassandra / ScyllaDB", "cassandra://user:password@host:9042/keyspace?tls=true"},
	{"redis", "Redis / Valkey", "redis://:password@host:6379/0 (rediss:// for TLS)"},
	{"sqlite", "SQLite", "file name inside the SQLite directory, e.g. app.db"},
	{"s3", "S3 / MinIO / R2", "s3://ACCESS:SECRET@host:9000/bucket?secure=false (bucket optional)"},
	{"sftp", "SFTP / SSH files", "start directory, e.g. /srv/files or . (fill in the SSH section below)"},
	{"local", "Local folder", "full path, e.g. /home/you/data"},
}

// kindSelect lets the user pick the engine when adding; it is fixed when
// editing. The option text carries an example of the location format, so no
// script is needed to switch placeholders.
func kindSelect(editing bool, kind string, localFiles bool) elem.Node {
	if kind == "" {
		kind = "mongo"
	}
	options := make([]elem.Node, 0, len(kindHints))
	for _, hint := range kindHints {
		if hint.Kind == "local" && !localFiles && kind != "local" {
			continue
		}
		props := attrs.Props{attrs.Value: hint.Kind}
		if hint.Kind == kind {
			props[attrs.Selected] = "true"
		}
		options = append(options, elem.Option(props, elem.Text(hint.Label+" – "+hint.Placeholder)))
	}
	props := attrs.Props{attrs.Name: "kind", attrs.ID: "kind"}
	if editing {
		props["disabled"] = "true"
	}
	return elem.Select(props, options...)
}
