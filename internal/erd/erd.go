// Package erd lays out and draws entity-relationship diagrams as SVG. It knows
// nothing about databases: callers pass tables and the foreign keys between
// them. Tables are arranged in columns so that referenced tables stand left of
// the tables that reference them.
package erd

import (
	"sort"
	"strings"
)

// Column is one row of a table box.
type Column struct {
	Name, Type string
	PK, FK     bool
}

// Table is one box. URL, if set, makes the box a link.
type Table struct {
	Name    string
	Columns []Column
	URL     string
}

// Relation is a foreign key from table From to table To.
type Relation struct {
	Name                   string
	From, To               string
	FromColumns, ToColumns []string
}

const (
	charWidth  = 7.2 // monospace, 12 px
	headerH    = 28.0
	rowH       = 20.0
	boxPad     = 12.0
	layerGap   = 110.0
	rowGap     = 36.0
	margin     = 24.0
	maxColumns = 40 // more columns are cut with a "… n more" row
	maxTypeLen = 18
	gridPerRow = 4
)

// box is a placed table.
type box struct {
	table    Table
	columns  []Column // shown columns
	more     int      // columns left out
	x, y     float64
	w, h     float64
	layer    int
	nameCols int
}

// edge is a placed relation.
type edge struct {
	relation Relation
	from, to *box
}

// Diagram is a finished layout.
type Diagram struct {
	boxes         []*box
	edges         []edge
	Width, Height float64
	// Isolated counts tables without relations, drawn below the connected ones.
	Isolated int
}

// Layout places tables and relations. Relations that name an unknown table
// are ignored. The result is deterministic.
func Layout(tables []Table, relations []Relation) *Diagram {
	diagram := &Diagram{}
	byName := map[string]*box{}
	sorted := append([]Table(nil), tables...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, table := range sorted {
		if _, dup := byName[table.Name]; dup {
			continue
		}
		b := newBox(table)
		byName[table.Name] = b
		diagram.boxes = append(diagram.boxes, b)
	}
	connected := map[*box]bool{}
	for _, relation := range relations {
		from, to := byName[relation.From], byName[relation.To]
		if from == nil || to == nil {
			continue
		}
		diagram.edges = append(diagram.edges, edge{relation: relation, from: from, to: to})
		connected[from], connected[to] = true, true
	}

	var linked, isolated []*box
	for _, b := range diagram.boxes {
		if connected[b] {
			linked = append(linked, b)
		} else {
			isolated = append(isolated, b)
		}
	}
	layers := assignLayers(linked, diagram.edges)
	orderLayers(layers, diagram.edges)

	x, bottom := margin, margin
	for _, layer := range layers {
		width, y := 0.0, margin
		for _, b := range layer {
			b.x, b.y = x, y
			y += b.h + rowGap
			width = max(width, b.w)
		}
		x += width + layerGap
		bottom = max(bottom, y-rowGap)
		diagram.Width = max(diagram.Width, x-layerGap+margin)
	}
	diagram.Isolated = len(isolated)
	if len(isolated) > 0 {
		y := bottom
		if len(linked) > 0 {
			y += rowGap * 1.5
		}
		for start := 0; start < len(isolated); start += gridPerRow {
			x, rowHeight := margin, 0.0
			for _, b := range isolated[start:min(start+gridPerRow, len(isolated))] {
				b.x, b.y = x, y
				x += b.w + rowGap
				rowHeight = max(rowHeight, b.h)
				diagram.Width = max(diagram.Width, x-rowGap+margin)
			}
			y += rowHeight + rowGap
			bottom = y - rowGap
		}
	}
	diagram.Height = bottom + margin
	diagram.Width = max(diagram.Width, 2*margin)
	return diagram
}

func newBox(table Table) *box {
	b := &box{table: table}
	shown := table.Columns
	if len(shown) > maxColumns {
		b.more = len(shown) - maxColumns
		shown = shown[:maxColumns]
	}
	b.columns = shown
	nameCols, typeCols := len([]rune(table.Name))+2, 0
	for _, column := range shown {
		nameCols = max(nameCols, len([]rune(column.Name))+3)
		typeCols = max(typeCols, len([]rune(shortType(column.Type))))
	}
	b.nameCols = nameCols
	b.w = float64(nameCols+typeCols+3)*charWidth + 2*boxPad
	rows := len(shown)
	if b.more > 0 {
		rows++
	}
	b.h = headerH + float64(rows)*rowH + 6
	return b
}

func shortType(text string) string {
	runes := []rune(text)
	if len(runes) > maxTypeLen {
		return string(runes[:maxTypeLen-1]) + "…"
	}
	return text
}

// assignLayers puts every table one layer to the right of the tables it
// references. Cycles are cut where the walk first meets them.
func assignLayers(boxes []*box, edges []edge) [][]*box {
	parents := map[*box][]*box{}
	for _, e := range edges {
		if e.from != e.to {
			parents[e.from] = append(parents[e.from], e.to)
		}
	}
	state := map[*box]int{} // 0 new, 1 walking, 2 done
	var depth func(b *box) int
	depth = func(b *box) int {
		if state[b] == 2 {
			return b.layer
		}
		state[b] = 1
		layer := 0
		for _, parent := range parents[b] {
			if state[parent] == 1 {
				continue // a cycle: ignore this reference for layering
			}
			layer = max(layer, depth(parent)+1)
		}
		b.layer, state[b] = layer, 2
		return layer
	}
	highest := 0
	for _, b := range boxes {
		highest = max(highest, depth(b))
	}
	layers := make([][]*box, highest+1)
	for _, b := range boxes { // boxes are sorted by name
		layers[b.layer] = append(layers[b.layer], b)
	}
	return layers
}

// orderLayers reduces crossings: boxes move toward the average position of
// their neighbours, sweeping right and left a few times.
func orderLayers(layers [][]*box, edges []edge) {
	neighbours := map[*box][]*box{}
	for _, e := range edges {
		if e.from != e.to {
			neighbours[e.from] = append(neighbours[e.from], e.to)
			neighbours[e.to] = append(neighbours[e.to], e.from)
		}
	}
	position := map[*box]float64{}
	record := func() {
		for _, layer := range layers {
			for index, b := range layer {
				position[b] = float64(index)
			}
		}
	}
	record()
	sweep := func(index, reference int) {
		layer := layers[index]
		score := map[*box]float64{}
		for _, b := range layer {
			total, count := 0.0, 0
			for _, other := range neighbours[b] {
				if other.layer == reference {
					total += position[other]
					count++
				}
			}
			score[b] = position[b]
			if count > 0 {
				score[b] = total / float64(count)
			}
		}
		sort.SliceStable(layer, func(i, j int) bool { return score[layer[i]] < score[layer[j]] })
		record()
	}
	for round := 0; round < 4; round++ {
		for index := 1; index < len(layers); index++ {
			sweep(index, index-1)
		}
		for index := len(layers) - 2; index >= 0; index-- {
			sweep(index, index+1)
		}
	}
}

// rowY is the vertical centre of a column row in a box; unknown columns and
// the header map to the header's centre.
func (b *box) rowY(column string) float64 {
	for index, candidate := range b.columns {
		if candidate.Name == column {
			return b.y + headerH + float64(index)*rowH + rowH/2
		}
	}
	return b.y + headerH/2
}

// Mermaid renders the diagram as a Mermaid erDiagram, a text format other tools
// understand.
func Mermaid(tables []Table, relations []Relation) string {
	var out strings.Builder
	out.WriteString("erDiagram\n")
	sorted := append([]Table(nil), tables...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	known := map[string]bool{}
	for _, table := range sorted {
		known[table.Name] = true
		out.WriteString("    " + mermaidName(table.Name) + " {\n")
		for _, column := range table.Columns {
			marks := ""
			switch {
			case column.PK && column.FK:
				marks = " PK, FK"
			case column.PK:
				marks = " PK"
			case column.FK:
				marks = " FK"
			}
			out.WriteString("        " + mermaidType(column.Type) + " " + mermaidName(column.Name) + marks + "\n")
		}
		out.WriteString("    }\n")
	}
	for _, relation := range relations {
		if known[relation.From] && known[relation.To] {
			out.WriteString("    " + mermaidName(relation.To) + " ||--o{ " + mermaidName(relation.From) + " : " + mermaidLabel(relation.Name) + "\n")
		}
	}
	return out.String()
}

// mermaidName keeps identifiers Mermaid accepts bare; anything else is
// replaced by underscores.
func mermaidName(name string) string {
	var out strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			out.WriteRune(r)
		default:
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "_"
	}
	return out.String()
}

func mermaidType(text string) string {
	fields := strings.Fields(strings.ToLower(text))
	if len(fields) == 0 {
		return "unknown"
	}
	return mermaidName(fields[0])
}

func mermaidLabel(name string) string {
	return `"` + strings.NewReplacer(`"`, "'", "\n", " ", "\r", " ").Replace(name) + `"`
}
