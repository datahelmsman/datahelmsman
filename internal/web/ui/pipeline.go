package ui

import (
	"encoding/json"
	"strconv"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// PipelineStageView is one stage card of the designer.
type PipelineStageView struct {
	Op, Body string
	Enabled  bool
	// Fields are the field names offered for completion in this stage.
	Fields []string
	// Err is the stage's problem; Skipped explains a stage that did not run.
	Err     string
	Skipped bool
	// Docs are the preview documents, already rendered.
	Docs []DocCard
	// First and Last disable the move buttons.
	First, Last bool
}

// PipelineView is the whole designer.
type PipelineView struct {
	// Action is the URL the form posts to.
	Action string
	Stages []PipelineStageView
	// Operators are the stage choices; Completions are the operator names offered
	// while typing.
	Operators, Completions []string
	// Text is the pipeline as shell text; CollectionURL and CodeURL open it
	// elsewhere (empty when there is nothing to open).
	Text, CollectionURL, CodeURL string
	// Error is a problem with the whole request.
	Error string
	// MaxStages hides the add button once reached.
	MaxStages int
}

var stageHints = map[string]string{
	"$match": "{status: \"A\", qty: {$gt: 5}}", "$group": "{_id: \"$status\", total: {$sum: \"$qty\"}}",
	"$project": "{name: 1, total: {$multiply: [\"$price\", \"$qty\"]}}", "$sort": "{total: -1}", "$limit": "10", "$skip": "10",
	"$unwind": "\"$tags\"", "$lookup": "{from: \"orders\", localField: \"_id\", foreignField: \"userId\", as: \"orders\"}",
	"$addFields": "{fullName: {$concat: [\"$first\", \" \", \"$last\"]}}", "$set": "{done: true}", "$unset": "[\"tmp\"]",
	"$count": "\"n\"", "$sample": "{size: 5}", "$replaceRoot": "{newRoot: \"$address\"}", "$sortByCount": "\"$status\"",
}

func stageCard(index int, stage PipelineStageView, view PipelineView) elem.Node {
	number := strconv.Itoa(index)
	options := make([]elem.Node, 0, len(view.Operators))
	for _, operator := range view.Operators {
		props := attrs.Props{attrs.Value: operator}
		if operator == stage.Op {
			props[attrs.Selected] = "true"
		}
		options = append(options, elem.Option(props, elem.Text(operator)))
	}
	fields, _ := json.Marshal(stage.Fields)
	completions, _ := json.Marshal(view.Completions)
	button := func(action, label, title string, disabled bool) elem.Node {
		props := attrs.Props{attrs.Type: "submit", attrs.Name: "act", attrs.Value: action, attrs.Title: title, attrs.Class: "stage-btn"}
		if disabled {
			props[attrs.Disabled] = "true"
		}
		return elem.Button(props, elem.Text(label))
	}
	enabled := attrs.Props{attrs.Type: "checkbox", attrs.Name: "on." + number, attrs.Value: "on", attrs.Title: "Include this stage",
		htmx.HXPost: view.Action, htmx.HXTarget: "#designer", htmx.HXSwap: "outerHTML", htmx.HXInclude: "#designer-form", htmx.HXTrigger: "change"}
	if stage.Enabled {
		enabled[attrs.Checked] = "true"
	}
	selectProps := attrs.Props{attrs.Name: "op." + number, htmx.HXPost: view.Action, htmx.HXTarget: "#designer", htmx.HXSwap: "outerHTML",
		htmx.HXInclude: "#designer-form", htmx.HXTrigger: "change"}
	head := elem.Div(attrs.Props{attrs.Class: "stage-head"},
		elem.Span(attrs.Props{attrs.Class: "stage-no"}, elem.Text(strconv.Itoa(index+1))),
		elem.Input(enabled),
		elem.Select(selectProps, options...),
		button("up."+number, "↑", "Move up", stage.First),
		button("down."+number, "↓", "Move down", stage.Last),
		button("del."+number, "✕", "Remove stage", false),
	)
	body := elem.Textarea(attrs.Props{
		attrs.Name: "body." + number, attrs.Rows: "4", attrs.Class: "stage-body", "spellcheck": "false", "autocomplete": "off",
		attrs.Placeholder: stageHints[stage.Op], "data-fields": string(fields), "data-ops": string(completions),
	}, elem.Text(stage.Body))
	children := []elem.Node{head, body}
	switch {
	case stage.Err != "":
		children = append(children, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(stage.Err)))
	case stage.Skipped && !stage.Enabled:
		children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Disabled: this stage is not part of the pipeline.")))
	case stage.Skipped:
		children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Not run because an earlier stage failed.")))
	default:
		cards := make([]elem.Node, 0, len(stage.Docs))
		for _, doc := range stage.Docs {
			cards = append(cards, elem.Div(attrs.Props{attrs.Class: "mcard"}, doc.Body))
		}
		summary := strconv.Itoa(len(stage.Docs)) + " documents in the preview"
		if len(stage.Docs) == 1 {
			summary = "1 document in the preview"
		}
		children = append(children, elem.Details(attrs.Props{attrs.Class: "stage-out", "open": "true"},
			elem.Summary(nil, elem.Text("Output: "+summary)), elem.Div(attrs.Props{attrs.Class: "mcards"}, cards...)))
	}
	class := "stage"
	if !stage.Enabled {
		class += " off"
	}
	return elem.Div(attrs.Props{attrs.Class: class}, children...)
}

// PipelineDesigner renders the stage list with its previews. It is the part
// htmx replaces after every change.
func PipelineDesigner(view PipelineView) elem.Node {
	cards := make([]elem.Node, 0, len(view.Stages))
	for index, stage := range view.Stages {
		cards = append(cards, stageCard(index, stage, view))
	}
	actions := []elem.Node{elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "act", attrs.Value: "run"}, elem.Text("▶ Run"))}
	if len(view.Stages) < view.MaxStages {
		actions = append(actions, elem.Button(attrs.Props{attrs.Type: "submit", attrs.Name: "act", attrs.Value: "add"}, elem.Text("+ Stage")))
	}
	children := []elem.Node{
		elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "n", attrs.Value: strconv.Itoa(len(view.Stages))}),
	}
	if view.Error != "" {
		children = append(children, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(view.Error)))
	}
	children = append(children, cards...)
	children = append(children, elem.Div(attrs.Props{attrs.Class: "sql-buttons"}, actions...))
	form := elem.Form(attrs.Props{
		attrs.Method: "post", attrs.Action: view.Action, attrs.ID: "designer-form",
		htmx.HXPost: view.Action, htmx.HXTarget: "#designer", htmx.HXSwap: "outerHTML",
	}, children...)

	out := []elem.Node{form}
	if view.CollectionURL != "" {
		out = append(out, elem.Details(attrs.Props{attrs.Class: "stage-out"},
			elem.Summary(nil, elem.Text("Pipeline as text")),
			elem.Pre(attrs.Props{attrs.Class: "sql-ddl"}, elem.Code(nil, elem.Text(view.Text))),
			elem.P(nil,
				elem.A(attrs.Props{attrs.Href: view.CollectionURL}, elem.Text("Open in the collection view")), elem.Text(" · "),
				elem.A(attrs.Props{attrs.Href: view.CodeURL}, Icon("code"), elem.Text(" Code")))))
	}
	return elem.Div(attrs.Props{attrs.ID: "designer"}, out...)
}

// PipelinePage is the designer page: heading, designer and the script that
// completes field and operator names.
func PipelinePage(crumbs elem.Node, collection string, designer elem.Node, scriptURL string) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "pipeline"},
		crumbs,
		elem.H1(nil, elem.Text("Aggregation pipeline: "+collection)),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Each stage shows the documents it produces. Type $ or a field name for suggestions; Tab or Enter accepts.")),
		designer,
		elem.Script(attrs.Props{attrs.Src: scriptURL, attrs.Defer: "true"}),
	)
}
