package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

const maxEditorColumns = 64

func (s *Server) newTableURL(conn string) string {
	return s.url("c/" + url.PathEscape(conn) + "/new-table")
}

func (s *Server) databasesURL(conn string) string {
	return s.url("c/" + url.PathEscape(conn) + "/databases")
}

// editorFromForm reads the table editor fields. Rows without a name and a
// type are skipped, so spare rows cost nothing.
func editorFromForm(form url.Values) (ui.SQLTableEditor, sqldb.TableSpec) {
	count, _ := strconv.Atoi(form.Get("rows"))
	count = min(max(count, 1), maxEditorColumns)
	editor := ui.SQLTableEditor{Schema: form.Get("schema"), Name: strings.TrimSpace(form.Get("name"))}
	spec := sqldb.TableSpec{Schema: editor.Schema, Name: editor.Name}
	for index := 0; index < count; index++ {
		field := func(name string) string { return form.Get("c" + strconv.Itoa(index) + "." + name) }
		column := ui.SQLEditorColumn{
			Name: strings.TrimSpace(field("name")), Type: strings.TrimSpace(field("type")), Default: field("default"),
			PK: field("pk") != "", NotNull: field("notnull") != "", Auto: field("auto") != "",
		}
		editor.Columns = append(editor.Columns, column)
		if column.Name == "" && column.Type == "" {
			continue
		}
		spec.Columns = append(spec.Columns, sqldb.ColumnSpec{
			Name: column.Name, Type: column.Type, Default: column.Default, PK: column.PK, NotNull: column.NotNull, AutoIncrement: column.Auto,
		})
	}
	return editor, spec
}

func (s *Server) editorBase(r *http.Request, conn string, editor ui.SQLTableEditor) (ui.SQLTableEditor, error) {
	schemas, err := s.backend.SQLSchemas(r.Context(), conn)
	if err != nil {
		return editor, err
	}
	types, err := s.backend.SQLColumnTypes(r.Context(), conn)
	if err != nil {
		return editor, err
	}
	editor.Schemas, editor.Types = schemas, types
	editor.Action, editor.BackURL = s.newTableURL(conn), s.connURL(conn)
	if editor.Schema == "" && len(schemas) > 0 {
		editor.Schema = schemas[0]
		for _, schema := range schemas { // prefer the usual default schema
			if schema == "public" || schema == "main" {
				editor.Schema = schema
			}
		}
	}
	return editor, nil
}

func (s *Server) sqlNewTablePage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if s.sqlConnReadOnly(r, conn) {
		s.redirectWithFlash(w, r, s.connURL(conn), "This connection is read-only.")
		return
	}
	editor, err := s.editorBase(r, conn, ui.SQLTableEditor{Columns: []ui.SQLEditorColumn{
		{Name: "id", Type: "integer", PK: true, Auto: true}, {}, {},
	}})
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	s.sqlPage(w, r, "New table", ui.SQLTableEditorView(editor))
}

// sqlNewTable handles the editor's three buttons: add a column, preview the
// SQL, create the table.
func (s *Server) sqlNewTable(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	editor, spec := editorFromForm(r.PostForm)
	mode := r.PostFormValue("mode")
	if mode == "addrow" && len(editor.Columns) < maxEditorColumns {
		editor.Columns = append(editor.Columns, ui.SQLEditorColumn{})
	}
	editor, err := s.editorBase(r, conn, editor)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	status := http.StatusOK
	var runErr error
	switch mode {
	case "preview":
		editor.SQL, runErr = s.backend.SQLPreviewTable(r.Context(), conn, spec)
	case "create":
		var statement string
		statement, runErr = s.backend.SQLCreateTable(r.Context(), conn, spec)
		if runErr == nil {
			s.redirectWithFlash(w, r, s.sqlTableURL(conn, spec.Schema, spec.Name), "Table created!")
			return
		}
		editor.SQL = statement
	}
	switch {
	case runErr == nil:
	case errors.Is(runErr, sqldb.ErrBadSpec), errors.Is(runErr, sqldb.ErrBadValue):
		editor.Error, status = runErr.Error(), http.StatusBadRequest
	case errors.Is(runErr, sqldb.ErrReadOnly):
		editor.Error, status = runErr.Error(), http.StatusForbidden
	case errors.Is(runErr, sqldb.ErrNotFound):
		editor.Error, status = "That schema does not exist.", http.StatusBadRequest
	default:
		s.sqlFail(w, r, runErr, conn)
		return
	}
	render(w, status, ui.InjectCSRF(ui.SQLTableEditorView(editor), s.sessions.get(w, r).CSRF).Render())
}

func (s *Server) sqlDropTable(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	err := s.backend.SQLDropTable(r.Context(), conn, schema, table)
	s.sqlWriteResult(w, r, err, conn, s.connURL(conn), "Dropped "+schema+"."+table+"!")
}

func (s *Server) sqlDatabasesPage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	list, err := s.backend.SQLDatabases(r.Context(), conn)
	if errors.Is(err, sqldb.ErrUnsupported) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	canWrite := !s.sqlConnReadOnly(r, conn)
	rows := make([]ui.SQLDatabaseRow, 0, len(list))
	for _, database := range list {
		row := ui.SQLDatabaseRow{Name: database.Name, Owner: database.Owner, Current: database.Current, Size: humanBytes(database.Size)}
		if database.Size < 0 {
			row.Size = "–"
		}
		if !s.opts.ReadOnly {
			row.ConnectAction = s.databasesURL(conn) + "/" + url.PathEscape(database.Name) + "/connect"
		}
		if canWrite && !s.opts.NoDelete {
			row.DropAction = s.databasesURL(conn) + "/" + url.PathEscape(database.Name)
		}
		rows = append(rows, row)
	}
	create := ""
	if canWrite {
		create = s.databasesURL(conn)
	}
	s.sqlPage(w, r, "Databases", ui.SQLDatabasesView(rows, create))
}

func (s *Server) sqlCreateDatabase(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	err := s.backend.SQLCreateDatabase(r.Context(), conn, strings.TrimSpace(r.PostFormValue("name")))
	s.sqlWriteResult(w, r, err, conn, s.databasesURL(conn), "Database created!")
}

func (s *Server) sqlDropDatabase(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.PathValue("name")
	// htmx puts the answer of its prompt into this header; typing the name is
	// the confirmation that guards the irreversible step.
	if r.Header.Get("HX-Prompt") != name {
		s.formError(w, r, http.StatusBadRequest, "The name you typed does not match; nothing was dropped.", s.databasesURL(conn))
		return
	}
	err := s.backend.SQLDropDatabase(r.Context(), conn, name)
	s.sqlWriteResult(w, r, err, conn, s.databasesURL(conn), "Database dropped!")
}

func (s *Server) sqlConnectDatabase(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.PathValue("name")
	err := s.backend.AddDerivedConnection(s.principal(r), conn, name)
	s.finish(w, r, err, conn, "", "", s.url("/"), s.databasesURL(conn), "Connection added!")
}

func (s *Server) deleteSQLiteFile(w http.ResponseWriter, r *http.Request) {
	err := s.backend.DeleteSQLiteDatabase(s.principal(r), r.PathValue("conn"))
	back := s.url("/")
	if r.URL.Query().Get("from") == "admin" {
		back = s.url("admin/connections")
	}
	s.finish(w, r, err, "", "", "", back, back, "Database file deleted!")
}
