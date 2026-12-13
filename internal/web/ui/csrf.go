package ui

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
)

// InjectCSRF adds the hidden _csrf field to every form that posts, so forms
// also work without JavaScript (htmx requests carry the token in a header).
// It walks the element tree in place and returns the same node.
func InjectCSRF(node elem.Node, token string) elem.Node {
	element, ok := node.(*elem.Element)
	if !ok {
		return node
	}
	if element.Tag == "form" && element.Attrs[attrs.Method] == "post" {
		element.Children = append(element.Children,
			elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "_csrf", attrs.Value: token}))
	}
	for _, child := range element.Children {
		InjectCSRF(child, token)
	}
	return node
}
