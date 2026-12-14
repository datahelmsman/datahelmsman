package erd

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func shop() ([]Table, []Relation) {
	tables := []Table{
		{Name: "orders", URL: "/t/orders", Columns: []Column{{Name: "id", Type: "integer", PK: true}, {Name: "customer_id", Type: "integer", FK: true}, {Name: "total", Type: "numeric(10,2)"}}},
		{Name: "customers", URL: "/t/customers", Columns: []Column{{Name: "id", Type: "integer", PK: true}, {Name: "email", Type: "text"}, {Name: "referrer_id", Type: "integer", FK: true}}},
		{Name: "items", Columns: []Column{{Name: "order_id", Type: "integer", PK: true, FK: true}, {Name: "sku", Type: "text", PK: true}}},
		{Name: "audit_log", Columns: []Column{{Name: "id", Type: "integer", PK: true}}},
		{Name: "settings", Columns: []Column{{Name: "k", Type: "text", PK: true}}},
	}
	relations := []Relation{
		{Name: "orders_customer", From: "orders", To: "customers", FromColumns: []string{"customer_id"}, ToColumns: []string{"id"}},
		{Name: "items_order", From: "items", To: "orders", FromColumns: []string{"order_id"}, ToColumns: []string{"id"}},
		{Name: "customer_referrer", From: "customers", To: "customers", FromColumns: []string{"referrer_id"}, ToColumns: []string{"id"}},
		{Name: "ghost", From: "orders", To: "missing", FromColumns: []string{"x"}, ToColumns: []string{"y"}},
	}
	return tables, relations
}

func TestLayoutPlacesReferencedTablesLeft(t *testing.T) {
	tables, relations := shop()
	d := Layout(tables, relations)
	pos := map[string]*box{}
	for _, b := range d.boxes {
		pos[b.table.Name] = b
	}
	if !(pos["customers"].x < pos["orders"].x && pos["orders"].x < pos["items"].x) {
		t.Errorf("columns: customers %.0f, orders %.0f, items %.0f", pos["customers"].x, pos["orders"].x, pos["items"].x)
	}
	if len(d.edges) != 3 {
		t.Errorf("edges = %d, want 3 (the relation to an unknown table is dropped)", len(d.edges))
	}
	if d.Isolated != 2 || pos["audit_log"].y <= pos["items"].y {
		t.Errorf("isolated = %d, audit_log at y=%.0f", d.Isolated, pos["audit_log"].y)
	}
}

func TestBoxesNeverOverlapAndFitTheCanvas(t *testing.T) {
	var tables []Table
	var relations []Relation
	for index := 0; index < 30; index++ {
		name := string(rune('a'+index%26)) + string(rune('a'+index/26))
		tables = append(tables, Table{Name: name, Columns: []Column{{Name: "id", PK: true, Type: "int"}, {Name: "parent", FK: true, Type: "int"}}})
		if index > 0 {
			relations = append(relations, Relation{From: name, To: tables[index/2].Name, FromColumns: []string{"parent"}, ToColumns: []string{"id"}})
		}
	}
	d := Layout(tables, relations)
	for i, a := range d.boxes {
		if a.x < 0 || a.y < 0 || a.x+a.w > d.Width || a.y+a.h > d.Height {
			t.Errorf("%s leaves the canvas: %.0f,%.0f %.0fx%.0f in %.0fx%.0f", a.table.Name, a.x, a.y, a.w, a.h, d.Width, d.Height)
		}
		for _, b := range d.boxes[i+1:] {
			if a.x < b.x+b.w && b.x < a.x+a.w && a.y < b.y+b.h && b.y < a.y+a.h {
				t.Errorf("%s overlaps %s", a.table.Name, b.table.Name)
			}
		}
	}
}

func TestLayoutIsDeterministicAndSurvivesCycles(t *testing.T) {
	tables := []Table{{Name: "a", Columns: []Column{{Name: "id"}}}, {Name: "b", Columns: []Column{{Name: "id"}}}, {Name: "c", Columns: []Column{{Name: "id"}}}}
	cycle := []Relation{
		{From: "a", To: "b", FromColumns: []string{"id"}, ToColumns: []string{"id"}},
		{From: "b", To: "c", FromColumns: []string{"id"}, ToColumns: []string{"id"}},
		{From: "c", To: "a", FromColumns: []string{"id"}, ToColumns: []string{"id"}},
	}
	first := Layout(tables, cycle).SVG(false)
	for range 5 {
		if again := Layout(tables, cycle).SVG(false); again != first {
			t.Fatal("layout changed between runs")
		}
	}
}

func TestSVGIsWellFormedAndEscapesNames(t *testing.T) {
	hostile := `<script>alert(1)</script>"&'`
	tables := []Table{
		{Name: hostile, URL: `/x?a=1&b="2"`, Columns: []Column{{Name: hostile, Type: hostile, PK: true}}},
		{Name: "ok", Columns: []Column{{Name: "ref", Type: "int", FK: true}}},
	}
	relations := []Relation{{Name: hostile, From: "ok", To: hostile, FromColumns: []string{"ref"}, ToColumns: []string{hostile}}}
	for _, standalone := range []bool{false, true} {
		svg := Layout(tables, relations).SVG(standalone)
		if strings.Contains(svg, "<script>") {
			t.Fatalf("unescaped markup:\n%s", svg)
		}
		decoder := xml.NewDecoder(strings.NewReader(svg))
		for {
			if _, err := decoder.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("standalone=%v: not well-formed XML: %v\n%s", standalone, err, svg)
			}
		}
		if standalone != strings.HasPrefix(svg, "<?xml") {
			t.Errorf("standalone=%v prefix wrong", standalone)
		}
	}
}

func TestLongTablesAreCut(t *testing.T) {
	columns := make([]Column, 60)
	for index := range columns {
		columns[index] = Column{Name: "c" + string(rune('a'+index%26)), Type: "a-very-long-type-name-indeed"}
	}
	svg := Layout([]Table{{Name: "wide", Columns: columns}}, nil).SVG(false)
	if !strings.Contains(svg, "… 20 more") || !strings.Contains(svg, "a-very-long-type-…") {
		t.Errorf("svg lacks truncation marks:\n%s", svg)
	}
}

func TestMermaid(t *testing.T) {
	tables, relations := shop()
	tables[0].Name = "or ders" // names are made safe
	relations[0].From = "or ders"
	text := Mermaid(tables, relations)
	for _, want := range []string{"erDiagram", "or_ders {", "integer id PK", "integer customer_id FK", `customers ||--o{ or_ders : "orders_customer"`} {
		if !strings.Contains(text, want) {
			t.Errorf("mermaid lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "missing") {
		t.Errorf("relation to an unknown table was written:\n%s", text)
	}
}
