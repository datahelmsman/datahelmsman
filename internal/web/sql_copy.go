package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// sqlCopyTargets lists the connections tables of conn can be copied to.
func (s *Server) sqlCopyTargets(r *http.Request, conn string) []ui.Choice {
	kind := s.backend.ConnectionKind(conn)
	if s.opts.ReadOnly || !service.CanCopySQL(kind) {
		return nil
	}
	var choices []ui.Choice
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		if view.ID != conn && !view.ReadOnly && view.EffectiveKind() == kind {
			choices = append(choices, ui.Choice{Value: view.ID, Label: view.Name})
		}
	}
	return choices
}

// sqlCopyURL is the copy form for a schema or table; empty without a target.
func (s *Server) sqlCopyURL(r *http.Request, conn, schema, table string) string {
	if len(s.sqlCopyTargets(r, conn)) == 0 {
		return ""
	}
	target := s.url("c/" + url.PathEscape(conn) + "/sql-copy")
	if schema != "" {
		target = withQuery(target, url.Values{"schema": {schema}, "table": {table}})
	}
	return target
}

func (s *Server) sqlCopyPage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	schemas, err := s.backend.SQLSchemas(r.Context(), conn)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	kind := s.backend.ConnectionKind(conn)
	s.sqlPage(w, r, "Copy", ui.SQLCopy(ui.SQLCopyForm{
		Action: s.url("c/" + url.PathEscape(conn) + "/sql-copy"), Targets: s.sqlCopyTargets(r, conn),
		Schemas: schemas, Rename: kind == config.KindMySQL || kind == config.KindMariaDB, Schema: r.URL.Query().Get("schema"), Table: r.URL.Query().Get("table"),
	}))
}

// sqlCopy shows what a copy would do, or with "start" runs it.
func (s *Server) sqlCopy(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	action := s.url("c/" + url.PathEscape(conn) + "/sql-copy")
	request := service.SQLCopyRequest{
		SourceConn: conn, Schema: r.PostFormValue("schema"), Table: r.PostFormValue("table"),
		DestConn: r.PostFormValue("dest_conn"), DestSchema: strings.TrimSpace(r.PostFormValue("dest_schema")), Replace: r.PostFormValue("replace") != "", Owner: s.principal(r).ID,
	}
	back := withQuery(action, url.Values{"schema": {request.Schema}, "table": {request.Table}})
	if s.opts.Accounts != nil && !s.backend.CanUse(s.principal(r), request.DestConn) {
		s.formError(w, r, http.StatusBadRequest, "Choose a target connection from the list.", back)
		return
	}
	var err error
	var plan sqldb.CopyPlan
	if r.PostFormValue("start") != "" {
		if _, err = s.backend.StartSQLCopy(r.Context(), request); err == nil {
			s.redirectWithFlash(w, r, s.url("tasks"), "Copy started.")
			return
		}
	} else if plan, err = s.backend.PlanSQLCopy(r.Context(), request); err == nil {
		render(w, http.StatusOK, ui.SQLCopyPlan(action, map[string]string{
			"dest_conn": request.DestConn, "dest_schema": request.DestSchema, "schema": request.Schema, "table": request.Table,
		}, plan).Render())
		return
	}
	switch {
	case errors.Is(err, sqldb.ErrCopyBlocked), errors.Is(err, sqldb.ErrNotFound), errors.Is(err, sqldb.ErrUnsupported), errors.Is(err, service.ErrWrongKind), errors.Is(err, service.ErrBadName):
		s.formError(w, r, http.StatusBadRequest, err.Error(), back)
	case errors.Is(err, service.ErrReadOnlyConnection):
		s.formError(w, r, http.StatusForbidden, err.Error(), back)
	default:
		s.sqlFail(w, r, err, conn)
	}
}
