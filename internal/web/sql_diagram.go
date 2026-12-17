package web

import (
	"errors"
	"net/http"
	"net/url"
	"sort"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/erd"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) diagramURL(conn, schema string) string {
	return s.url("c/" + url.PathEscape(conn) + "/erd/" + url.PathEscape(schema))
}

// diagramParts converts a schema graph into diagram input. Foreign keys into
// other schemas are left out and counted.
func (s *Server) diagramParts(conn, schema string, graph sqldb.SchemaGraph) (tables []erd.Table, relations []erd.Relation, foreign int) {
	for _, info := range graph.Tables {
		fk := map[string]bool{}
		for _, key := range info.ForeignKeys {
			for _, column := range key.Columns {
				fk[column] = true
			}
		}
		table := erd.Table{Name: info.Table.Name, URL: s.sqlTableURL(conn, schema, info.Table.Name)}
		for _, column := range info.Columns {
			table.Columns = append(table.Columns, erd.Column{Name: column.Name, Type: column.Type, PK: column.PK > 0, FK: fk[column.Name]})
		}
		tables = append(tables, table)
		for _, key := range info.ForeignKeys {
			if key.RefSchema != schema {
				foreign++
				continue
			}
			relations = append(relations, erd.Relation{
				Name: key.Name, From: info.Table.Name, To: key.RefTable, FromColumns: key.Columns, ToColumns: key.RefColumns,
			})
		}
	}
	return tables, relations, foreign
}

// focusOn keeps one table and the tables it is directly related to.
func focusOn(name string, tables []erd.Table, relations []erd.Relation) ([]erd.Table, []erd.Relation) {
	keep := map[string]bool{name: true}
	var kept []erd.Relation
	for _, relation := range relations {
		if relation.From == name || relation.To == name {
			keep[relation.From], keep[relation.To] = true, true
			kept = append(kept, relation)
		}
	}
	var shown []erd.Table
	for _, table := range tables {
		if keep[table.Name] {
			shown = append(shown, table)
		}
	}
	return shown, kept
}

// sqlDiagram draws the tables of a schema and the foreign keys between them.
// ?table= limits it to one table and its neighbours; ?format=svg or mermaid
// downloads the diagram.
func (s *Server) sqlDiagram(w http.ResponseWriter, r *http.Request) {
	conn, schema := r.PathValue("conn"), r.PathValue("schema")
	graph, err := s.backend.SQLGraph(r.Context(), conn, schema)
	if err != nil {
		if errors.Is(err, sqldb.ErrNotFound) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		s.sqlFail(w, r, err, conn)
		return
	}
	tables, relations, foreign := s.diagramParts(conn, schema, graph)
	focus := r.URL.Query().Get("table")
	if focus != "" {
		tables, relations = focusOn(focus, tables, relations)
	}
	switch r.URL.Query().Get("format") {
	case "svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName("datahelmsman", schema, "diagram")+`.svg"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		_, _ = w.Write([]byte(erd.Layout(tables, relations).SVG(true)))
		return
	case "mermaid":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName("datahelmsman", schema, "diagram")+`.mmd"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write([]byte(erd.Mermaid(tables, relations)))
		return
	}

	schemas, _ := s.backend.SQLSchemas(r.Context(), conn)
	sort.Strings(schemas)
	base := s.diagramURL(conn, schema)
	view := ui.SQLDiagram{
		Schema: schema, SVG: erd.Layout(tables, relations).SVG(false), Tables: len(tables), Relations: len(relations),
		Skipped: graph.Skipped, Foreign: foreign, SVGURL: withQuery(base, focusValues(focus, "svg")), MermaidURL: withQuery(base, focusValues(focus, "mermaid")),
	}
	if focus != "" {
		view.Focus, view.AllURL = focus, base
	}
	for _, other := range schemas {
		if other != schema {
			view.Others = append(view.Others, ui.Link{Label: other, URL: s.diagramURL(conn, other)})
		}
	}
	s.sqlPage(w, r, "Diagram · "+schema, elem.Div(nil, ui.SQLDiagramView(view)))
}

func focusValues(focus, format string) url.Values {
	values := url.Values{"format": {format}}
	if focus != "" {
		values.Set("table", focus)
	}
	return values
}
