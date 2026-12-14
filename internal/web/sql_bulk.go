package web

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// maxBulkCell is the longest value the page editor offers as an input.
const maxBulkCell = 200

// sqlBulkForm shows the current page of a table with every plain value as an
// input, to be saved together.
func (s *Server) sqlBulkForm(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	view := parseSQLView(r.URL.Query())
	base := s.sqlTableURL(conn, schema, table)
	back := withQuery(base, view.values())
	if s.sqlConnReadOnly(r, conn) {
		s.redirectWithFlash(w, r, back, "This connection is read-only.")
		return
	}
	result, err := s.backend.SQLRead(r.Context(), conn, schema, table, sqldb.ReadRequest{
		Where: view.where, OrderBy: view.order, Limit: min(view.size, sqldb.MaxBatchChanges), Offset: (view.page - 1) * view.size,
		Sort: sortKeys(view), Match: view.match,
	})
	if err != nil {
		if errors.Is(err, sqldb.ErrBadFilter) {
			s.redirectWithFlash(w, r, back, err.Error())
			return
		}
		s.sqlFail(w, r, err, conn)
		return
	}
	if result.Keys == nil {
		s.redirectWithFlash(w, r, back, "This table cannot be edited: it has no primary key.")
		return
	}
	var pk []string
	form := ui.SQLBulkForm{
		Heading: "Edit " + schema + "." + table, Action: base + "/bulk", Ret: view.values().Encode(), BackURL: back,
		AllowDelete: !s.opts.NoDelete,
	}
	for _, column := range result.Columns {
		form.Columns = append(form.Columns, column.Name)
		if column.PK > 0 {
			pk = append(pk, column.Name)
		}
	}
	sort.SliceStable(pk, func(i, j int) bool { return pkPosition(result.Columns, pk[i]) < pkPosition(result.Columns, pk[j]) })
	for index, cells := range result.Rows {
		row := ui.SQLBulkRow{}
		if index < len(result.Keys) && result.Keys[index] != nil {
			for position, column := range pk {
				row.Key = append(row.Key, ui.SQLBulkKey{Column: column, Value: result.Keys[index][position]})
			}
		}
		for position, cell := range cells {
			column := result.Columns[position]
			item := ui.SQLBulkCell{Name: column.Name, Value: cell.Text, Null: cell.Null, Nullable: column.Nullable}
			if cell.Null {
				item.Value = ""
			}
			item.ReadOnly = column.PK > 0 || cell.Binary || cell.Truncated || len(row.Key) == 0 ||
				strings.ContainsAny(cell.Text, "\r\n") || utf8.RuneCountInString(cell.Text) > maxBulkCell
			row.Cells = append(row.Cells, item)
		}
		form.Rows = append(form.Rows, row)
	}
	s.sqlPage(w, r, "Edit page", ui.SQLBulkFormView(form))
}

// bulkField splits a field name like "v12:name" into its kind, row and column.
func bulkField(name string) (kind byte, row int, column string, ok bool) {
	if len(name) < 2 || !strings.ContainsRune("kvzopx", rune(name[0])) {
		return 0, 0, "", false
	}
	number, column, hasColumn := strings.Cut(name[1:], ":")
	if name[0] == 'x' {
		if hasColumn {
			return 0, 0, "", false
		}
	} else if !hasColumn || column == "" {
		return 0, 0, "", false
	}
	row, err := strconv.Atoi(number)
	if err != nil || row < 0 || row >= sqldb.MaxBatchChanges {
		return 0, 0, "", false
	}
	return name[0], row, column, true
}

// bulkChanges turns the submitted page into row changes, sending only what
// differs from the values the page was loaded with.
func bulkChanges(form map[string][]string, allowDelete bool) []sqldb.RowChange {
	type pending struct {
		key              map[string]string
		value, original  map[string]sqldb.FieldValue
		nullNow, nullWas map[string]bool
		delete           bool
	}
	rows := map[int]*pending{}
	get := func(row int) *pending {
		if rows[row] == nil {
			rows[row] = &pending{
				key: map[string]string{}, value: map[string]sqldb.FieldValue{}, original: map[string]sqldb.FieldValue{},
				nullNow: map[string]bool{}, nullWas: map[string]bool{},
			}
		}
		return rows[row]
	}
	for name, list := range form {
		kind, row, column, ok := bulkField(name)
		if !ok || len(list) == 0 {
			continue
		}
		p := get(row)
		switch kind {
		case 'k':
			p.key[column] = list[0]
		case 'v':
			p.value[column] = sqldb.FieldValue{Text: list[0]}
		case 'o':
			p.original[column] = sqldb.FieldValue{Text: list[0]}
		case 'z':
			p.nullNow[column] = true
		case 'p':
			p.nullWas[column] = true
		case 'x':
			p.delete = allowDelete
		}
	}
	order := make([]int, 0, len(rows))
	for index := range rows {
		order = append(order, index)
	}
	sort.Ints(order)
	var changes []sqldb.RowChange
	for _, index := range order {
		p := rows[index]
		if len(p.key) == 0 {
			continue
		}
		if p.delete {
			changes = append(changes, sqldb.RowChange{Key: p.key, Delete: true})
			continue
		}
		change := sqldb.RowChange{Key: p.key, Values: map[string]sqldb.FieldValue{}, Original: map[string]sqldb.FieldValue{}}
		for column, original := range p.original {
			was := sqldb.FieldValue{Text: original.Text, Null: p.nullWas[column]}
			now := sqldb.FieldValue{Text: strings.ReplaceAll(p.value[column].Text, "\r\n", "\n"), Null: p.nullNow[column]}
			if now.Null && was.Null || (!now.Null && !was.Null && now.Text == strings.ReplaceAll(was.Text, "\r\n", "\n")) {
				continue
			}
			change.Values[column], change.Original[column] = now, was
		}
		if len(change.Values) > 0 {
			changes = append(changes, change)
		}
	}
	return changes
}

// sqlBulkApply saves the page editor in one transaction.
func (s *Server) sqlBulkApply(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	view := returnView(r.PostFormValue("ret"))
	back := withQuery(s.sqlTableURL(conn, schema, table), view.values())
	changes := bulkChanges(r.PostForm, !s.opts.NoDelete)
	if len(changes) == 0 {
		s.redirectWithFlash(w, r, back, "No changes.")
		return
	}
	err := s.backend.SQLApplyChanges(r.Context(), conn, schema, table, changes)
	s.sqlWriteResult(w, r, err, conn, back, "Changed "+strconv.Itoa(len(changes))+" row(s).")
}
