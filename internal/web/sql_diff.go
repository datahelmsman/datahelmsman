package web

import (
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// sqlDiff compares the structure of a schema with a schema of another SQL
// connection (or another schema of the same one). The user must be allowed to
// use both connections.
func (s *Server) sqlDiff(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	query := r.URL.Query()
	form := ui.SQLDiffForm{
		Action: s.url("c/" + url.PathEscape(conn) + "/diff"), Left: s.backend.ConnectionName(conn),
		LeftSchema: query.Get("schema"), Right: query.Get("to"), RightSchema: query.Get("to_schema"),
	}
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		if config.IsSQL(view.EffectiveKind()) {
			form.Targets = append(form.Targets, ui.Link{Label: view.Name, URL: view.ID})
		}
	}
	if form.Right == "" {
		form.Right = conn
	}
	if form.LeftSchema == "" {
		if schemas, err := s.backend.SQLSchemas(r.Context(), conn); err == nil && len(schemas) > 0 {
			form.LeftSchema = schemas[0]
		}
	}
	if form.RightSchema == "" {
		form.RightSchema = form.LeftSchema
	}
	if query.Get("to") == "" {
		s.sqlPage(w, r, "Compare schemas", elem.Div(nil, ui.SQLDiffView(form)))
		return
	}
	if utf8.RuneCountInString(form.LeftSchema) > 100 || utf8.RuneCountInString(form.RightSchema) > 100 {
		http.Error(w, "schema name too long", http.StatusBadRequest)
		return
	}
	// The other connection gets the same check as the one in the path; an
	// unknown id and a foreign private one look the same.
	other := form.Right
	if !config.IsSQL(s.backend.ConnectionKind(other)) || (s.opts.Accounts != nil && !s.backend.CanUse(s.principal(r), other)) {
		http.Error(w, "unknown connection", http.StatusNotFound)
		return
	}
	left, err := s.backend.SQLGraph(r.Context(), conn, form.LeftSchema)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	right, err := s.backend.SQLGraph(r.Context(), other, form.RightSchema)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	for _, side := range []struct {
		name    string
		skipped int
	}{{"left", left.Skipped}, {"right", right.Skipped}} {
		if side.skipped > 0 {
			form.Notes = append(form.Notes, "The "+side.name+" schema has more than "+strconv.Itoa(sqldb.MaxGraphTables)+" tables; "+strconv.Itoa(side.skipped)+" were left out, so the result is incomplete.")
		}
	}
	form.Ran = true
	for _, change := range sqldb.DiffGraphs(left, right) {
		row := ui.SQLDiffRow{Kind: change.Kind, Table: change.Table, Column: change.Column, Detail: change.Detail}
		if change.Kind != sqldb.ChangeTableOnlyRight {
			row.URL = s.sqlTableURL(conn, form.LeftSchema, change.Table)
		}
		form.Changes = append(form.Changes, row)
	}
	s.sqlPage(w, r, "Compare schemas", elem.Div(nil, ui.SQLDiffView(form)))
}
