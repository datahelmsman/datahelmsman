package ui

import (
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/bsonfmt"
)

const (
	docMaxDepth  = 8   // deeper levels show only their size
	docMaxFields = 100 // fields per level; the rest is counted
	docMaxText   = 300 // characters of a string shown in the list
)

// DocCard is one document of the document view.
type DocCard struct {
	ID string
	// Href opens the document for editing; empty when it has no usable _id.
	Href string
	Body elem.Node
}

// DocumentBody renders a document as a field list in the way MongoDB Compass
// does: one line per field, nested documents and arrays as foldable groups.
// Folding uses <details>, so no script is needed.
func DocumentBody(document bson.Raw, maxBytes int) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "mdoc"}, docFields(document, 0, maxBytes)...)
}

func docFields(raw bson.Raw, depth, maxBytes int) []elem.Node {
	elements, err := raw.Elements()
	if err != nil {
		return []elem.Node{elem.Div(attrs.Props{attrs.Class: "mfield"}, elem.Text("(unreadable document: "+err.Error()+")"))}
	}
	nodes := make([]elem.Node, 0, min(len(elements), docMaxFields)+1)
	for index, element := range elements {
		if index == docMaxFields {
			nodes = append(nodes, elem.Div(attrs.Props{attrs.Class: "mfield mmore"},
				elem.Text(fmt.Sprintf("… %d more fields", len(elements)-docMaxFields))))
			break
		}
		nodes = append(nodes, docField(element.Key(), element.Value(), depth, maxBytes))
	}
	return nodes
}

func docField(key string, value bson.RawValue, depth, maxBytes int) elem.Node {
	name := elem.Span(attrs.Props{attrs.Class: "mkey"}, elem.Text(key))
	switch value.Type {
	case bson.TypeEmbeddedDocument, bson.TypeArray:
		var container bson.Raw
		if value.Type == bson.TypeArray {
			container = bson.Raw(value.Array())
		} else {
			container = value.Document()
		}
		count := 0
		if elements, err := container.Elements(); err == nil {
			count = len(elements)
		}
		summary := fmt.Sprintf("Object (%d %s)", count, plural(count, "field", "fields"))
		if value.Type == bson.TypeArray {
			summary = fmt.Sprintf("Array (%d)", count)
		}
		label := elem.Span(attrs.Props{attrs.Class: "mtype"}, elem.Text(summary))
		if depth+1 >= docMaxDepth || len(value.Value) > maxBytes && maxBytes > 0 {
			return elem.Div(attrs.Props{attrs.Class: "mfield"}, name, elem.Text(": "), label)
		}
		return elem.Details(attrs.Props{attrs.Class: "mgroup"},
			elem.Summary(nil, name, elem.Text(": "), label),
			elem.Div(attrs.Props{attrs.Class: "mchildren"}, docFields(container, depth+1, maxBytes)...))
	}
	return elem.Div(attrs.Props{attrs.Class: "mfield"}, name, elem.Text(": "), docScalar(value, maxBytes))
}

func docScalar(value bson.RawValue, maxBytes int) elem.Node {
	class := "mval syn-" + syntaxClass(bsonfmt.SyntaxKindOf(value))
	if maxBytes > 0 && len(value.Value) > maxBytes {
		return elem.Span(attrs.Props{attrs.Class: "mval syn-type"}, elem.Text(fmt.Sprintf("(%d bytes, too large to show)", len(value.Value))))
	}
	if text, ok := value.StringValueOK(); ok {
		if utf8.RuneCountInString(text) > docMaxText {
			text = string([]rune(text)[:docMaxText]) + "…"
		}
		return elem.Span(attrs.Props{attrs.Class: class}, elem.Text(strconv.Quote(text)))
	}
	label, err := bsonfmt.ScalarLabel(value)
	if err != nil {
		label = "<" + value.Type.String() + ">"
	}
	return elem.Span(attrs.Props{attrs.Class: class}, elem.Text(label))
}

func syntaxClass(kind bsonfmt.SyntaxKind) string {
	switch kind {
	case bsonfmt.SyntaxString:
		return "string"
	case bsonfmt.SyntaxNumber:
		return "number"
	case bsonfmt.SyntaxBool:
		return "bool"
	case bsonfmt.SyntaxNull:
		return "null"
	case bsonfmt.SyntaxType:
		return "type"
	}
	return "none"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
