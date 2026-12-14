package erd

import (
	"fmt"
	"html"
	"math"
	"strings"
)

// style is embedded in standalone SVG files; inside a page the same classes
// are styled by the page's stylesheet.
const style = `.erd-box{fill:#1e222b;stroke:#4b5563}.erd-head{fill:#2f3b52}.erd-title{fill:#e5e7eb;font-weight:bold}` +
	`.erd-col{fill:#d1d5db}.erd-type{fill:#9ca3af}.erd-key{fill:#fbbf24;font-weight:bold}.erd-fk{fill:#60a5fa;font-weight:bold}` +
	`.erd-edge{fill:none;stroke:#60a5fa;stroke-width:1.4}.erd-arrow{fill:#60a5fa}.erd-note{fill:#9ca3af}` +
	`text{font-family:ui-monospace,Menlo,Consolas,monospace;font-size:12px}`

// SVG draws the diagram. With standalone the result is a complete SVG file
// with its own styles; otherwise it is an element to embed in HTML. All names
// are escaped, so table and column names from a database are safe here.
func (d *Diagram) SVG(standalone bool) string {
	var out strings.Builder
	width, height := int(math.Ceil(d.Width)), int(math.Ceil(d.Height))
	if standalone {
		out.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
		fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img">`, width, height, width, height)
		fmt.Fprintf(&out, "<style>%s</style>", style)
		fmt.Fprintf(&out, `<rect width="%d" height="%d" fill="#111418"/>`, width, height)
	} else {
		fmt.Fprintf(&out, `<svg class="erd" width="%d" height="%d" viewBox="0 0 %d %d" role="img" aria-label="Entity relationship diagram">`, width, height, width, height)
	}
	out.WriteString(`<defs><marker id="erd-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" class="erd-arrow"/></marker></defs>`)

	for _, e := range d.edges {
		out.WriteString(e.svg())
	}
	for _, b := range d.boxes {
		b.svg(&out)
	}
	if d.Isolated > 0 && len(d.edges) > 0 {
		// A label above the unconnected tables.
		top := math.MaxFloat64
		for _, b := range d.boxes {
			if !b.connectedIn(d.edges) {
				top = math.Min(top, b.y)
			}
		}
		fmt.Fprintf(&out, `<text class="erd-note" x="%.0f" y="%.0f">Tables without relations</text>`, margin, top-12)
	}
	out.WriteString("</svg>")
	return out.String()
}

func (b *box) connectedIn(edges []edge) bool {
	for _, e := range edges {
		if e.from == b || e.to == b {
			return true
		}
	}
	return false
}

func (b *box) svg(out *strings.Builder) {
	if b.table.URL != "" {
		fmt.Fprintf(out, `<a href="%s">`, html.EscapeString(b.table.URL))
	}
	fmt.Fprintf(out, `<g><title>%s</title>`, html.EscapeString(b.table.Name))
	fmt.Fprintf(out, `<rect class="erd-box" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="5"/>`, b.x, b.y, b.w, b.h)
	fmt.Fprintf(out, `<path class="erd-head" d="M%.1f,%.1f h%.1f v%.1f h-%.1f z"/>`, b.x+0.5, b.y+0.5, b.w-1, headerH-0.5, b.w-1)
	fmt.Fprintf(out, `<text class="erd-title" x="%.1f" y="%.1f">%s</text>`, b.x+boxPad, b.y+18, html.EscapeString(b.table.Name))
	typeX := b.x + boxPad + float64(b.nameCols+1)*charWidth
	for index, column := range b.columns {
		y := b.y + headerH + float64(index)*rowH + 14
		mark, class := "", ""
		switch {
		case column.PK:
			mark, class = "PK ", "erd-key"
		case column.FK:
			mark, class = "FK ", "erd-fk"
		}
		fmt.Fprintf(out, `<text x="%.1f" y="%.1f">`, b.x+boxPad, y)
		if mark != "" {
			fmt.Fprintf(out, `<tspan class="%s">%s</tspan>`, class, mark)
		}
		fmt.Fprintf(out, `<tspan class="erd-col">%s</tspan></text>`, html.EscapeString(column.Name))
		fmt.Fprintf(out, `<text class="erd-type" x="%.1f" y="%.1f">%s</text>`, typeX, y, html.EscapeString(shortType(column.Type)))
	}
	if b.more > 0 {
		y := b.y + headerH + float64(len(b.columns))*rowH + 14
		fmt.Fprintf(out, `<text class="erd-note" x="%.1f" y="%.1f">… %d more</text>`, b.x+boxPad, y, b.more)
	}
	out.WriteString("</g>")
	if b.table.URL != "" {
		out.WriteString("</a>")
	}
}

func (e edge) svg() string {
	fromColumn, toColumn := "", ""
	if len(e.relation.FromColumns) > 0 {
		fromColumn = e.relation.FromColumns[0]
	}
	if len(e.relation.ToColumns) > 0 {
		toColumn = e.relation.ToColumns[0]
	}
	y1, y2 := e.from.rowY(fromColumn), e.to.rowY(toColumn)
	var x1, x2, c1, c2 float64
	switch {
	case e.from.x > e.to.x+e.to.w-1: // the usual case: referenced table on the left
		x1, x2 = e.from.x, e.to.x+e.to.w
		bend := math.Max(40, (x1-x2)/2)
		c1, c2 = x1-bend, x2+bend
	default: // same column or a cycle: leave on the right side and come back
		x1, x2 = e.from.x+e.from.w, e.to.x+e.to.w
		bulge := 50 + math.Abs(y1-y2)/6
		c1, c2 = x1+bulge, x2+bulge
	}
	title := fmt.Sprintf("%s(%s) → %s(%s)", e.relation.From, strings.Join(e.relation.FromColumns, ", "), e.relation.To, strings.Join(e.relation.ToColumns, ", "))
	if e.relation.Name != "" {
		title = e.relation.Name + ": " + title
	}
	return fmt.Sprintf(`<path class="erd-edge" d="M%.1f,%.1f C%.1f,%.1f %.1f,%.1f %.1f,%.1f" marker-end="url(#erd-arrow)"><title>%s</title></path>`,
		x1, y1, c1, y1, c2, y2, x2, y2, html.EscapeString(title))
}
