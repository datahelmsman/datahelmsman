package ui

import (
	"encoding/json"
	"net/url"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

const htmxConfig = `{"responseHandling":[{"code":"204","swap":false},{"code":"[23]..","swap":true},{"code":"[45]..","swap":true,"error":true}]}`

// Page wraps content in the full HTML document. Every htmx request made from
// the page carries the CSRF token via hx-headers on the body.
func Page(baseURL, title, csrfToken string, content elem.Node) *elem.Element {
	headers, _ := json.Marshal(map[string]string{"X-CSRF-Token": csrfToken})
	return elem.Html(attrs.Props{attrs.Lang: "en"},
		elem.Head(nil,
			elem.Meta(attrs.Props{attrs.Charset: "utf-8"}),
			elem.Meta(attrs.Props{attrs.Name: "viewport", attrs.Content: "width=device-width, initial-scale=1"}),
			elem.Title(nil, elem.Text(title+" · go-mymongo-admin")),
			// htmx ignores 4xx/5xx responses by default; swap them so error
			// messages from the server reach the page.
			elem.Meta(attrs.Props{attrs.Name: "htmx-config", attrs.Content: htmxConfig}),
			elem.Script(attrs.Props{attrs.Src: baseURL + "static/htmx.min.js"}),
		),
		elem.Body(attrs.Props{htmx.HXHeaders: string(headers)},
			elem.Nav(nil, elem.A(attrs.Props{attrs.Href: baseURL}, elem.Text("go-mymongo-admin"))),
			elem.Main(nil, content),
		),
	)
}

// ConnectionRow is one saved connection as displayed in the list.
type ConnectionRow struct {
	Name     string
	URI      string // already redacted
	ReadOnly bool
	// Fixed connections come from the environment and cannot be changed.
	Fixed bool
	// EditURL and DeleteAction are empty when the action is not allowed.
	EditURL, DeleteAction string
}

// Connections renders the connection list with an htmx-driven ping button.
// addAction is the URL that saves a new connection; empty hides the form.
func Connections(baseURL string, rows []ConnectionRow, addAction string) elem.Node {
	items := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		status := "status-" + row.Name
		note := ""
		if row.ReadOnly {
			note += " [read-only]"
		}
		if row.Fixed {
			note += " [environment]"
		}
		children := []elem.Node{
			elem.A(attrs.Props{attrs.Href: baseURL + "c/" + url.PathEscape(row.Name) + "/"}, elem.Text(row.Name)),
			elem.Text(" " + row.URI + note + " "),
			elem.Button(attrs.Props{
				htmx.HXPost:   baseURL + "c/" + url.PathEscape(row.Name) + "/ping",
				htmx.HXTarget: "#" + status,
				htmx.HXSwap:   "innerHTML",
			}, elem.Text("Ping")),
			elem.Span(attrs.Props{attrs.ID: status}),
		}
		if row.EditURL != "" {
			children = append(children, elem.Text(" "), elem.A(attrs.Props{attrs.Href: row.EditURL}, elem.Text("Edit")))
		}
		if row.DeleteAction != "" {
			children = append(children, elem.Text(" "), DropButton(row.DeleteAction, "Remove", "Remove connection "+row.Name+"? The server itself is not touched."))
		}
		items = append(items, elem.Li(nil, children...))
	}
	page := []elem.Node{elem.H1(nil, elem.Text("Connections")), elem.Ul(nil, items...)}
	if addAction != "" {
		page = append(page, elem.H2(nil, elem.Text("Add connection")), ErrorSlot(), ConnectionForm("post", addAction, "", false))
	}
	return elem.Div(nil, page...)
}

// ConnectionForm adds (name given) or edits a connection. When editing, the
// stored URI is never shown; leaving the field empty keeps it.
func ConnectionForm(method, action, name string, readOnly bool) elem.Node {
	editing := name != ""
	nameProps := attrs.Props{attrs.Type: "text", attrs.Name: "name", attrs.Placeholder: "name", attrs.Required: "true"}
	uriProps := attrs.Props{attrs.Type: "text", attrs.Name: "uri", attrs.Placeholder: "mongodb://user:password@host:27017/?authSource=admin", attrs.Size: "60", "autocomplete": "off"}
	if editing {
		nameProps[attrs.Value] = name
		nameProps["readonly"] = "true"
		uriProps[attrs.Placeholder] = "new URI (leave empty to keep the current one)"
	} else {
		uriProps[attrs.Required] = "true"
	}
	box := attrs.Props{attrs.Type: "checkbox", attrs.Name: "read_only", attrs.Value: "on", attrs.ID: "read_only"}
	if readOnly {
		box[attrs.Checked] = "true"
	}
	return actionForm(method, action,
		elem.Input(nameProps), elem.Input(uriProps),
		elem.Input(box), elem.Label(attrs.Props{attrs.For: "read_only"}, elem.Text("Read-only")),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save")),
	)
}

// PingResult renders the fragment returned by the ping action.
// Details are logged server-side, never shown, since errors may name hosts.
func PingResult(err error) elem.Node {
	if err != nil {
		return elem.Text("unreachable")
	}
	return elem.Text("ok")
}

// SignIn renders the sign-in form with the hints password managers look for.
func SignIn(action, csrfToken, message string) elem.Node {
	children := []elem.Node{elem.H1(nil, elem.Text("Sign in"))}
	if message != "" {
		children = append(children, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(message)))
	}
	children = append(children, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action},
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "_csrf", attrs.Value: csrfToken}),
		elem.Label(attrs.Props{attrs.For: "username"}, elem.Text("Username")),
		elem.Input(attrs.Props{attrs.Type: "text", attrs.ID: "username", attrs.Name: "username", attrs.Autocomplete: "username", attrs.Required: "true"}),
		elem.Label(attrs.Props{attrs.For: "password"}, elem.Text("Password")),
		elem.Input(attrs.Props{attrs.Type: "password", attrs.ID: "password", attrs.Name: "password", attrs.Autocomplete: "current-password", attrs.Required: "true"}),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Sign in")),
	))
	return elem.Div(nil, children...)
}
