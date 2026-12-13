package web

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// Primary key values travel as k.<column>=<value> query parameters, so a
// record has a plain, bookmarkable URL. Names and values are checked against
// the catalog by the service before they reach SQL.
const keyPrefix = "k."

func keyFromQuery(values url.Values) map[string]string {
	key := map[string]string{}
	for name, list := range values {
		if column, ok := strings.CutPrefix(name, keyPrefix); ok && len(list) == 1 {
			key[column] = list[0]
		}
	}
	return key
}

func (s *Server) rowURL(base string, columns []string, values []string, view sqlView) string {
	query := url.Values{"ret": {view.values().Encode()}}
	for index, column := range columns {
		query.Set(keyPrefix+column, values[index])
	}
	return base + "/row?" + query.Encode()
}

// returnView decodes the ret parameter back into a view; unknown parameters
// are dropped by the round trip through parseSQLView.
func returnView(raw string) sqlView {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return parseSQLView(nil)
	}
	return parseSQLView(values)
}

// sqlConnReadOnly reports whether the connection (or the whole app) refuses writes.
func (s *Server) sqlConnReadOnly(r *http.Request, conn string) bool {
	if s.opts.ReadOnly {
		return true
	}
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		if view.ID == conn {
			return view.ReadOnly
		}
	}
	return false
}

func isTextual(columnType string) bool {
	lower := strings.ToLower(columnType)
	for _, binary := range []string{"bytea", "blob", "binary", "varbinary", "image"} {
		if strings.Contains(lower, binary) {
			return false
		}
	}
	return true
}

func (s *Server) sqlNewForm(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	view := returnView(r.URL.Query().Get("ret"))
	info, err := s.backend.SQLColumns(r.Context(), conn, schema, table)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	base := s.sqlTableURL(conn, schema, table)
	if !info.Editable() || s.sqlConnReadOnly(r, conn) {
		s.redirectWithFlash(w, r, withQuery(base, view.values()), "This table cannot be edited.")
		return
	}
	form := ui.SQLRecordForm{
		Heading: "New record in " + schema + "." + table, Method: "post", Action: base + "/rows", Insert: true,
		Ret: view.values().Encode(), BackURL: withQuery(base, view.values()),
	}
	for _, column := range info.Columns {
		field := ui.SQLField{Name: column.Name, Type: column.Type, Nullable: column.Nullable, HasDefault: column.Default != nil || column.Extra != ""}
		if !isTextual(column.Type) {
			field.ReadOnly, field.Value, field.Note = true, "", "binary data cannot be entered here; the column gets its default or NULL"
		}
		form.Fields = append(form.Fields, field)
	}
	s.sqlPage(w, r, "New record", ui.SQLRecordFormView(form))
}

// fieldValues reads f.<col>, n.<col> (NULL) and d.<col> (default) form fields.
func fieldValues(form url.Values, allowDefault bool) map[string]sqldb.FieldValue {
	values := map[string]sqldb.FieldValue{}
	names := map[string]bool{}
	for name := range form {
		if len(name) > 2 && name[1] == '.' && strings.ContainsRune("fnd", rune(name[0])) {
			names[name[2:]] = true
		}
	}
	for column := range names {
		value := sqldb.FieldValue{Text: form.Get("f." + column)}
		switch {
		case allowDefault && form.Get("d."+column) != "":
			value.Default = true
		case form.Get("n."+column) != "":
			value.Null = true
		}
		if value.Default || form.Has("f."+column) || value.Null {
			values[column] = value
		}
	}
	return values
}

func (s *Server) sqlInsert(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	view := returnView(r.PostFormValue("ret"))
	back := withQuery(s.sqlTableURL(conn, schema, table), view.values())
	err := s.backend.SQLInsert(r.Context(), conn, schema, table, fieldValues(r.PostForm, true))
	s.sqlWriteResult(w, r, err, conn, back, "Record added!")
}

func (s *Server) sqlRowForm(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	query := r.URL.Query()
	view := returnView(query.Get("ret"))
	base := s.sqlTableURL(conn, schema, table)
	back := withQuery(base, view.values())
	key := keyFromQuery(query)
	row, err := s.backend.SQLRow(r.Context(), conn, schema, table, key)
	switch {
	case errors.Is(err, sqldb.ErrNotFound):
		s.redirectWithFlash(w, r, back, "Record not found!")
		return
	case errors.Is(err, sqldb.ErrNoPrimaryKey):
		s.redirectWithFlash(w, r, back, "This table cannot be edited.")
		return
	case err != nil:
		s.sqlFail(w, r, err, conn)
		return
	}
	readOnly := s.sqlConnReadOnly(r, conn)
	form := ui.SQLRecordForm{
		Heading: "Record in " + schema + "." + table, Method: "put", Action: rowActionURL(base, key, view),
		Revision: row.Revision, Ret: view.values().Encode(), BackURL: back,
	}
	if !readOnly && !s.opts.NoDelete {
		form.DeleteAction = form.Action
	}
	for index, column := range row.Info.Columns {
		cell := row.Cells[index]
		field := ui.SQLField{Name: column.Name, Type: column.Type, Value: cell.Text, Null: cell.Null, Nullable: column.Nullable}
		switch {
		case cell.Null:
			field.Value = ""
		case cell.Binary:
			field.ReadOnly, field.Note = true, "binary data is not editable here"
		}
		if column.PK > 0 {
			field.ReadOnly, field.Note = true, "primary key"
		}
		if readOnly {
			field.ReadOnly = true
			if field.Null {
				field.Value = "NULL"
			}
		}
		form.Fields = append(form.Fields, field)
	}
	s.sqlPage(w, r, "Record", ui.SQLRecordFormView(form))
}

// rowActionURL is the URL for PUT and DELETE of one record.
func rowActionURL(base string, key map[string]string, view sqlView) string {
	names := make([]string, 0, len(key))
	for name := range key {
		names = append(names, name)
	}
	sort.Strings(names)
	query := url.Values{"ret": {view.values().Encode()}}
	for _, name := range names {
		query.Set(keyPrefix+name, key[name])
	}
	return base + "/row?" + query.Encode()
}

func (s *Server) sqlUpdate(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	view := returnView(r.PostFormValue("ret"))
	back := withQuery(s.sqlTableURL(conn, schema, table), view.values())
	key, revision := keyFromQuery(r.URL.Query()), r.PostFormValue("revision")

	// Send only what the user changed. Rewriting untouched columns would
	// round-trip every value through text and could alter data the form
	// cannot represent exactly.
	row, err := s.backend.SQLRow(r.Context(), conn, schema, table, key)
	if err != nil {
		s.sqlWriteResult(w, r, err, conn, back, "")
		return
	}
	if revision != "" && revision != row.Revision {
		s.sqlWriteResult(w, r, sqldb.ErrConflict, conn, back, "")
		return
	}
	values := changedValues(row, fieldValues(r.PostForm, false))
	if len(values) == 0 {
		s.redirectWithFlash(w, r, back, "No changes.")
		return
	}
	err = s.backend.SQLUpdate(r.Context(), conn, schema, table, key, revision, values)
	s.sqlWriteResult(w, r, err, conn, back, "Record saved!")
}

// changedValues drops submitted values that equal the stored ones. Browsers
// send line breaks in textareas as CRLF, so both sides are normalised.
func changedValues(row sqldb.Row, submitted map[string]sqldb.FieldValue) map[string]sqldb.FieldValue {
	current := map[string]sqldb.Cell{}
	for index, column := range row.Info.Columns {
		current[column.Name] = row.Cells[index]
	}
	changed := map[string]sqldb.FieldValue{}
	for name, value := range submitted {
		value.Text = strings.ReplaceAll(value.Text, "\r\n", "\n")
		cell, known := current[name]
		same := known && ((value.Null && cell.Null) ||
			(!value.Null && !cell.Null && value.Text == strings.ReplaceAll(cell.Text, "\r\n", "\n")))
		if !same {
			changed[name] = value
		}
	}
	return changed
}

func (s *Server) sqlDelete(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	view := returnView(r.URL.Query().Get("ret"))
	back := withQuery(s.sqlTableURL(conn, schema, table), view.values())
	err := s.backend.SQLDelete(r.Context(), conn, schema, table, keyFromQuery(r.URL.Query()))
	s.sqlWriteResult(w, r, err, conn, back, "Record deleted!")
}

// sqlWriteResult redirects after success and shows problems with the user's
// input next to the form. Server messages about data (constraint violations,
// bad numbers) are shown because the user typed that data.
func (s *Server) sqlWriteResult(w http.ResponseWriter, r *http.Request, err error, conn, back, message string) {
	switch {
	case err == nil:
		s.redirectWithFlash(w, r, back, message)
	case errors.Is(err, sqldb.ErrConflict):
		s.formError(w, r, http.StatusConflict, err.Error()+". Go back and reload to see the current values.", back)
	case errors.Is(err, sqldb.ErrReadOnly):
		s.formError(w, r, http.StatusForbidden, err.Error(), back)
	case errors.Is(err, sqldb.ErrBadValue), errors.Is(err, sqldb.ErrNoPrimaryKey):
		s.formError(w, r, http.StatusBadRequest, err.Error(), back)
	case errors.Is(err, sqldb.ErrNotFound):
		s.redirectWithFlash(w, r, back, "Record not found!")
	default:
		s.sqlFail(w, r, err, conn)
	}
}
