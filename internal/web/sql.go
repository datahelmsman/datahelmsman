package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

const defaultSQLPageSize = 50

// connectionHome opens the start page of a connection: the document view for
// MongoDB, the table workspace for SQL engines. The two never share a page.
func (s *Server) connectionHome(w http.ResponseWriter, r *http.Request) {
	if config.IsStorage(s.backend.ConnectionKind(r.PathValue("conn"))) {
		s.renderFiles(w, r, r.PathValue("conn"), "")
		return
	}
	if config.IsKV(s.backend.ConnectionKind(r.PathValue("conn"))) {
		s.kvKeys(w, r)
		return
	}
	if config.IsCB(s.backend.ConnectionKind(r.PathValue("conn"))) {
		s.cbHome(w, r)
		return
	}
	if config.IsCQL(s.backend.ConnectionKind(r.PathValue("conn"))) {
		s.cqlHome(w, r)
		return
	}
	if config.IsSQL(s.backend.ConnectionKind(r.PathValue("conn"))) {
		name := s.backend.ConnectionName(r.PathValue("conn"))
		s.sqlPage(w, r, name, ui.SQLWelcome(name))
		return
	}
	s.databases(w, r)
}

func (s *Server) sqlTreeURL(conn, schema string) string {
	return s.url("c/" + url.PathEscape(conn) + "/sqltree/" + url.PathEscape(schema))
}

func (s *Server) sqlTableURL(conn, schema, table string) string {
	return s.url("c/" + url.PathEscape(conn) + "/sql/" + url.PathEscape(schema) + "/" + url.PathEscape(table))
}

// isFragmentRequest tells htmx swaps (which want only the working area) from
// full page loads, including htmx history restores.
func isFragmentRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true"
}

// sqlPage renders main inside the workspace, or alone for htmx swaps.
func (s *Server) sqlPage(w http.ResponseWriter, r *http.Request, title string, main elem.Node) {
	s.workspace(w, r, http.StatusOK, title, main)
}

// sqlNav is the explorer's entry links of a SQL connection.
func (s *Server) sqlNav(r *http.Request, conn string, readOnly bool) ui.SQLNav {
	base := s.url("c/" + url.PathEscape(conn))
	links := ui.SQLNav{DiffURL: base + "/diff", SearchURL: base + "/search", ConsoleURL: s.consoleURL(conn), DumpURL: base + "/dump"}
	if len(s.storageChoices(r, true)) > 0 {
		links.DumpSaveURL = s.saveURL(conn, "/c/"+url.PathEscape(conn)+"/dump")
	}
	links.CopyURL = s.sqlCopyURL(r, conn, "", "")
	if !readOnly {
		links.NewTableURL = base + "/new-table"
	}
	if sqldb.KindHasDatabases(s.backend.ConnectionKind(conn)) {
		links.DatabasesURL = base + "/databases"
	}
	return links
}

func (s *Server) sqlTree(w http.ResponseWriter, r *http.Request) {
	conn, schema := r.PathValue("conn"), r.PathValue("schema")
	tables, err := s.backend.SQLTables(r.Context(), conn, schema)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	nodes := make([]ui.SQLTableNode, 0, len(tables))
	for _, table := range tables {
		nodes = append(nodes, ui.SQLTableNode{Name: table.Name, View: table.View, URL: s.sqlTableURL(conn, schema, table.Name)})
	}
	render(w, http.StatusOK, ui.SQLTree(nodes, s.diagramURL(conn, schema)).Render())
}

// sqlView is the state of the table page, carried in the query string so
// that every view is a bookmarkable, reloadable URL.
type sqlView struct {
	tab, where, order, sort string
	desc                    bool
	page, size              int
	// match holds the column = value conditions of foreign key links.
	match []sqldb.Match
}

func parseSQLView(values url.Values) sqlView {
	view := sqlView{
		tab: values.Get("tab"), where: strings.TrimSpace(values.Get("where")), order: strings.TrimSpace(values.Get("order")),
		sort: values.Get("sort"), desc: values.Get("dir") == "desc", page: 1, size: defaultSQLPageSize,
	}
	if view.tab != "structure" && view.tab != "ddl" {
		view.tab = "data"
	}
	if n, err := strconv.Atoi(values.Get("page")); err == nil && n > 0 {
		view.page = n
	}
	if n, err := strconv.Atoi(values.Get("size")); err == nil && n > 0 {
		view.size = min(n, sqldb.MaxPageSize)
	}
	view.match = matchFromQuery(values)
	return view
}

// matchFromQuery reads m[column]=value parameters, ordered by column.
func matchFromQuery(values url.Values) []sqldb.Match {
	var match []sqldb.Match
	for key, list := range values {
		column, ok := strings.CutSuffix(strings.TrimPrefix(key, "m["), "]")
		if !strings.HasPrefix(key, "m[") || !ok || column == "" || len(list) == 0 {
			continue
		}
		match = append(match, sqldb.Match{Column: column, Value: list[0]})
	}
	sort.Slice(match, func(i, j int) bool { return match[i].Column < match[j].Column })
	return match
}

// values encodes the view, leaving out defaults to keep URLs short.
func (v sqlView) values() url.Values {
	values := url.Values{}
	if v.tab != "data" {
		values.Set("tab", v.tab)
	}
	if v.where != "" {
		values.Set("where", v.where)
	}
	if v.order != "" {
		values.Set("order", v.order)
	}
	if v.sort != "" {
		values.Set("sort", v.sort)
		if v.desc {
			values.Set("dir", "desc")
		}
	}
	for _, match := range v.match {
		values.Set("m["+match.Column+"]", match.Value)
	}
	if v.page > 1 {
		values.Set("page", strconv.Itoa(v.page))
	}
	if v.size != defaultSQLPageSize {
		values.Set("size", strconv.Itoa(v.size))
	}
	return values
}

func withQuery(base string, values url.Values) string {
	if len(values) == 0 {
		return base
	}
	return base + "?" + values.Encode()
}

func (s *Server) sqlTable(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	view := parseSQLView(r.URL.Query())
	base := s.sqlTableURL(conn, schema, table)

	var body elem.Node
	var isView bool
	switch view.tab {
	case "structure", "ddl":
		info, err := s.backend.SQLDescribe(r.Context(), conn, schema, table)
		if err != nil {
			s.sqlFail(w, r, err, conn)
			return
		}
		isView = info.Table.View
		if view.tab == "ddl" {
			body = ui.SQLDDLView(info.DDL)
		} else {
			body = ui.SQLStructureView(s.structureView(r, conn, schema, info))
		}
	default:
		result, err := s.backend.SQLRead(r.Context(), conn, schema, table, sqldb.ReadRequest{
			Where: view.where, OrderBy: view.order, Limit: view.size, Offset: (view.page - 1) * view.size,
			Sort: sortKeys(view), Match: view.match,
		})
		grid := s.grid(conn, base, view, result)
		if !s.sqlConnReadOnly(r, conn) {
			s.gridEditing(&grid, base, view, result)
		}
		switch {
		case errors.Is(err, sqldb.ErrBadFilter):
			grid.Error = err.Error()
		case err != nil:
			s.sqlFail(w, r, err, conn)
			return
		}
		body = ui.SQLDataView(grid)
		// The data tab does not load the table info; ask the listing.
		isView = s.isView(r, conn, schema, table)
	}
	tabs := []ui.SQLTab{
		{Label: "Data", URL: base, Active: view.tab == "data"},
		{Label: "Structure", URL: withQuery(base, url.Values{"tab": {"structure"}}), Active: view.tab == "structure"},
		{Label: "DDL", URL: withQuery(base, url.Values{"tab": {"ddl"}}), Active: view.tab == "ddl"},
	}
	drop := ""
	if !s.sqlConnReadOnly(r, conn) && !s.opts.NoDelete {
		drop = base
	}
	var exports []ui.Link
	saveable := len(s.storageChoices(r, true)) > 0
	if view.tab == "data" {
		selection := url.Values{}
		for key, list := range view.values() {
			if key != "tab" && key != "page" && key != "size" {
				selection[key] = list
			}
		}
		for _, format := range sqldb.ExportFormats {
			next := url.Values{"format": {format}}
			for key, list := range selection {
				next[key] = list
			}
			label := map[string]string{"csv": "CSV", "json": "JSON", "jsonl": "JSON lines", "sql": "INSERTs"}[format]
			link := ui.Link{Label: label, URL: base + "/export?" + next.Encode()}
			if saveable {
				link.SaveURL = s.saveURL(conn, "/c/"+url.PathEscape(conn)+"/sql/"+url.PathEscape(schema)+"/"+url.PathEscape(table)+"/export?"+next.Encode())
			}
			exports = append(exports, link)
		}
	}
	var tools []ui.Link
	if view.tab == "data" {
		selection := view.values()
		selection.Del("page")
		tools = append(tools, ui.Link{Icon: "code", Label: "Code", URL: withQuery(base+"/snippet", selection)})
	}
	if target := s.sqlCopyURL(r, conn, schema, table); target != "" {
		tools = append(tools, ui.Link{Icon: "db", Label: "Copy to…", URL: target})
	}
	tools = append(tools, ui.Link{Icon: "diagram", Label: "Diagram", URL: withQuery(s.diagramURL(conn, schema), url.Values{"table": {table}})})
	if !isView && view.tab == "data" && !s.sqlConnReadOnly(r, conn) {
		tools = append(tools, ui.Link{Icon: "edit", Label: "Edit page", URL: withQuery(base+"/bulk", view.values())})
	}
	if !isView && !s.sqlConnReadOnly(r, conn) {
		tools = append(tools, ui.Link{Icon: "import", Label: "Import CSV", URL: base + "/import"})
	}
	s.sqlPage(w, r, schema+"."+table, elem.Div(nil, ui.SQLTableHeader(schema, table, isView, tabs, drop, base+"/dump", exports, tools), body))
}

func (s *Server) isView(r *http.Request, conn, schema, table string) bool {
	tables, err := s.backend.SQLTables(r.Context(), conn, schema)
	if err != nil {
		return false
	}
	for _, candidate := range tables {
		if candidate.Name == table {
			return candidate.View
		}
	}
	return false
}

func sortKeys(view sqlView) []sqldb.SortKey {
	if view.sort == "" {
		return nil
	}
	return []sqldb.SortKey{{Column: view.sort, Desc: view.desc}}
}

func (s *Server) grid(conn, base string, view sqlView, result sqldb.Result) ui.SQLGrid {
	grid := ui.SQLGrid{Action: base, Where: view.where, Order: view.order, Size: view.size, Hidden: map[string]string{}}
	for _, match := range view.match {
		grid.Hidden["m["+match.Column+"]"] = match.Value
		clear := view
		clear.page = 1
		clear.match = slices.DeleteFunc(slices.Clone(view.match), func(other sqldb.Match) bool { return other.Column == match.Column })
		grid.Matches = append(grid.Matches, ui.SQLMatch{Label: match.Column + " = " + match.Value, ClearURL: withQuery(base, clear.values())})
	}
	if view.sort != "" {
		grid.Hidden["sort"] = view.sort
		if view.desc {
			grid.Hidden["dir"] = "desc"
		}
	}
	for _, column := range result.Columns {
		next := view
		next.page = 1
		mark := ""
		if view.sort == column.Name {
			next.desc = !view.desc
			mark = "▲"
			if view.desc {
				mark = "▼"
			}
		} else {
			next.sort, next.desc = column.Name, false
		}
		grid.Columns = append(grid.Columns, ui.SQLGridColumn{
			Name: column.Name, Type: column.Type, PK: column.PK > 0, SortURL: withQuery(base, next.values()), Mark: mark,
		})
	}
	for _, row := range result.Rows {
		cells := make([]ui.SQLCell, len(row))
		for index, cell := range row {
			cells[index] = ui.SQLCell{Text: cell.Text, Null: cell.Null, Binary: cell.Binary, Truncated: cell.Truncated}
		}
		grid.Rows = append(grid.Rows, cells)
	}
	s.linkForeignKeys(&grid, conn, result)
	offset := (view.page - 1) * view.size
	switch {
	case len(result.Rows) == 0:
		grid.Summary = "no rows"
	default:
		grid.Summary = strconv.Itoa(offset+1) + "–" + strconv.Itoa(offset+len(result.Rows)) + " of " + strconv.FormatInt(result.Total, 10)
	}
	if view.page > 1 {
		prev := view
		prev.page--
		grid.PrevURL = withQuery(base, prev.values())
	}
	if int64(offset+len(result.Rows)) < result.Total {
		next := view
		next.page++
		grid.NextURL = withQuery(base, next.values())
	}
	return grid
}

// linkForeignKeys turns the cells of foreign key columns into links to the
// referenced rows. A key needs all its columns filled with whole, readable
// values; otherwise its cells stay plain text.
func (s *Server) linkForeignKeys(grid *ui.SQLGrid, conn string, result sqldb.Result) {
	position := map[string]int{}
	for index, column := range result.Columns {
		position[column.Name] = index
	}
	for _, key := range result.ForeignKeys {
		if len(key.Columns) == 0 || len(key.Columns) != len(key.RefColumns) {
			continue
		}
		indexes := make([]int, len(key.Columns))
		usable := true
		for index, column := range key.Columns {
			at, ok := position[column]
			indexes[index], usable = at, usable && ok
		}
		if !usable {
			continue
		}
		target := s.sqlTableURL(conn, key.RefSchema, key.RefTable)
		for rowIndex, row := range grid.Rows {
			match := url.Values{}
			for index, at := range indexes {
				cell := row[at]
				if cell.Null || cell.Binary || cell.Truncated {
					match = nil
					break
				}
				match.Set("m["+key.RefColumns[index]+"]", cell.Text)
			}
			if match == nil {
				continue
			}
			for _, at := range indexes {
				if grid.Rows[rowIndex][at].Href == "" {
					grid.Rows[rowIndex][at].Href = target + "?" + match.Encode()
				}
			}
		}
	}
}

func (s *Server) structureView(r *http.Request, conn, schema string, info sqldb.TableInfo) ui.SQLStructure {
	var structure ui.SQLStructure
	for _, column := range info.Columns {
		item := ui.SQLStructureColumn{Name: column.Name, Type: column.Type, Nullable: column.Nullable, PK: column.PK > 0, Extra: column.Extra}
		if column.Default != nil {
			item.Default = *column.Default
		}
		structure.Columns = append(structure.Columns, item)
	}
	for _, index := range info.Indexes {
		unique := ""
		if index.Unique {
			unique = "unique"
		}
		structure.Indexes = append(structure.Indexes, [3]string{index.Name, unique, index.Definition})
	}
	for _, key := range info.ForeignKeys {
		relation := ui.SQLRelation{Name: key.Name, Definition: key.Definition}
		if key.RefTable != "" {
			relation.Target = key.RefTable
			if key.RefSchema != schema {
				relation.Target = key.RefSchema + "." + key.RefTable
			}
			relation.URL = s.sqlTableURL(conn, key.RefSchema, key.RefTable)
		}
		structure.ForeignKeys = append(structure.ForeignKeys, relation)
	}
	if !info.Table.View {
		// Optional: the structure is still useful when the scan fails.
		references, _ := s.backend.SQLReferencedBy(r.Context(), conn, schema, info.Table.Name)
		for _, reference := range references {
			structure.ReferencedBy = append(structure.ReferencedBy, ui.SQLRelation{
				Name: reference.Key.Name, Target: reference.Table, URL: s.sqlTableURL(conn, reference.Schema, reference.Table),
				Definition: reference.Key.Definition,
			})
		}
	}
	return structure
}

// sqlFail maps service errors to responses. Driver messages can name hosts
// or paths, so they are logged but not shown.
func (s *Server) sqlFail(w http.ResponseWriter, r *http.Request, err error, conn string) {
	switch {
	case errors.Is(err, service.ErrUnknownConnection), errors.Is(err, service.ErrWrongKind), errors.Is(err, sqldb.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	default:
		slog.Error("sql request failed", "path", r.URL.Path, "connection", conn, "error", err)
		s.unreachable(w, r, conn)
	}
}

// gridEditing adds the insert button and per-row edit links when the table
// has a primary key; otherwise it says why rows are read-only.
func (s *Server) gridEditing(grid *ui.SQLGrid, base string, view sqlView, result sqldb.Result) {
	var pk []string
	for _, column := range result.Columns {
		if column.PK > 0 {
			pk = append(pk, column.Name)
		}
	}
	if len(pk) == 0 {
		grid.ReadOnlyNote = "Rows are read-only: this table has no primary key."
		return
	}
	// Key columns are listed in key order, which scanRows also used.
	sort.SliceStable(pk, func(i, j int) bool { return pkPosition(result.Columns, pk[i]) < pkPosition(result.Columns, pk[j]) })
	grid.NewURL = withQuery(base+"/new", url.Values{"ret": {view.values().Encode()}})
	grid.EditURLs = make([]string, len(result.Rows))
	for index := range result.Rows {
		if index < len(result.Keys) && result.Keys[index] != nil {
			grid.EditURLs[index] = s.rowURL(base, pk, result.Keys[index], view)
		}
	}
}

func pkPosition(columns []sqldb.Column, name string) int {
	for _, column := range columns {
		if column.Name == name {
			return column.PK
		}
	}
	return 0
}
