package ui

import (
	_ "embed"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
)

// sprite holds every icon twice, as l-<name> (Catppuccin Latte) and
// d-<name> (Macchiato); icons/build.py generates it. The icons come from
// catppuccin/vscode-icons (MIT, icons/LICENSE) plus a few drawn in that style.
//
//go:embed icons/sprite.svg
var sprite string

// Sprite is the hidden SVG with all symbols; it is part of every full page.
func Sprite() elem.Node { return elem.Raw(sprite) }

// Icon is a 1em icon. Both flavors are emitted and CSS shows the one that
// matches the current theme.
func Icon(name string) elem.Node {
	return elem.Span(attrs.Props{attrs.Class: "ico", "aria-hidden": "true"},
		elem.Raw(`<svg class="ico-l"><use href="#l-`+name+`"/></svg><svg class="ico-d"><use href="#d-`+name+`"/></svg>`))
}

// Labeled is an icon followed by text.
func Labeled(icon, text string) []elem.Node {
	return []elem.Node{Icon(icon), elem.Text(" " + text)}
}
