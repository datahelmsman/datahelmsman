package ui

import (
	"strconv"
	"strings"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// SQLCopyForm asks what to copy where.
type SQLCopyForm struct {
	Action        string
	Targets       []Choice
	Schemas       []string
	Schema, Table string
	// Rename offers another database name in the target.
	Rename bool
}

// SQLCopy renders the form; its preview appears below.
func SQLCopy(form SQLCopyForm) elem.Node {
	title := elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("db"), elem.Text(" Copy to another database"))
	if len(form.Targets) == 0 {
		return elem.Div(nil, title, elem.P(nil, elem.Text("There is no other writable connection of the same kind.")))
	}
	schemas := make([]elem.Node, 0, len(form.Schemas))
	for _, schema := range form.Schemas {
		props := attrs.Props{attrs.Value: schema}
		if schema == form.Schema {
			props[attrs.Selected] = "true"
		}
		schemas = append(schemas, elem.Option(props, elem.Text(schema)))
	}
	targets := make([]elem.Node, 0, len(form.Targets))
	for _, choice := range form.Targets {
		targets = append(targets, elem.Option(attrs.Props{attrs.Value: choice.Value}, elem.Text(choice.Label)))
	}
	rename := elem.Node(elem.Span(nil))
	if form.Rename {
		rename = elem.Label(nil, elem.Text(" database there "),
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "dest_schema", attrs.Placeholder: "empty: the same name"}))
	}
	return elem.Div(nil,
		title,
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Structure and rows are copied. The preview tries the copy on the target without changing it.")),
		actionForm("post", form.Action,
			elem.Label(nil, elem.Text("schema "), elem.Select(attrs.Props{attrs.Name: "schema"}, schemas...)),
			elem.Label(nil, elem.Text(" table "), elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "table", attrs.Value: form.Table, attrs.Placeholder: "empty: the whole schema"})),
			elem.Label(nil, elem.Text(" to "), elem.Select(attrs.Props{attrs.Name: "dest_conn"}, targets...)),
			rename,
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Preview"))),
		ErrorSlot())
}

// SQLCopyPlan shows the preview and, if nothing blocks it, the start button.
// request holds the form values the preview was made for.
func SQLCopyPlan(action string, request map[string]string, plan sqldb.CopyPlan) elem.Node {
	list := func(heading string, items []string) elem.Node {
		if len(items) == 0 {
			return elem.Span(nil)
		}
		nodes := make([]elem.Node, len(items))
		for index, item := range items {
			nodes[index] = elem.Li(nil, elem.Text(item))
		}
		return elem.Div(nil, elem.H3(nil, elem.Text(heading)), elem.Ul(nil, nodes...))
	}
	replaced := make([]string, len(plan.Replace))
	for index, item := range plan.Replace {
		replaced[index] = item.Name + " (view)"
		if !item.View {
			replaced[index] = item.Name + " (" + strconv.FormatInt(item.Rows, 10) + " rows now)"
		}
	}
	children := []elem.Node{
		list("Cannot be copied", plan.Blockers),
		list("New in the target", plan.Create),
		list("Replaced", replaced),
		list("Left out", plan.Notes),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text(strings.Join([]string{
			"Not copied: procedures, functions, grants, comments.",
			"Replaced tables lose the grants they have in the target.",
		}, " "))),
	}
	if len(plan.Blockers) == 0 {
		fields := []elem.Node{}
		request["start"] = "1"
		for name, value := range request {
			fields = append(fields, elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: name, attrs.Value: value}))
		}
		if len(plan.Replace) > 0 {
			fields = append(fields, elem.Label(nil,
				elem.Input(attrs.Props{attrs.Type: "checkbox", attrs.Name: "replace", attrs.Value: "on", attrs.Required: "true"}),
				elem.Text(" replace what is listed above; its current rows are lost ")))
		}
		fields = append(fields, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Start copy")))
		children = append(children, actionForm("post", action, fields...))
	}
	return elem.Div(nil, children...)
}
