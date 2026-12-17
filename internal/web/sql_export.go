package web

import (
	"bufio"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// exportTypes maps an export format to its download type and file extension.
var exportTypes = map[string][2]string{
	sqldb.ExportCSV:   {"text/csv; charset=utf-8", ".csv"},
	sqldb.ExportJSON:  {"application/json", ".json"},
	sqldb.ExportLines: {"application/x-ndjson", ".jsonl"},
	sqldb.ExportSQL:   {"application/sql; charset=utf-8", ".sql"},
}

// sqlConsoleExport streams the result of one console statement. The statement
// is run again, read-only, so the file holds all rows, not the shown page.
func (s *Server) sqlConsoleExport(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	format := r.PostFormValue("format")
	kind, ok := exportTypes[format]
	if !ok || format == sqldb.ExportSQL {
		http.Error(w, "unknown export format", http.StatusBadRequest)
		return
	}
	download := safeName("datahelmsman", s.backend.ConnectionName(conn), "query", time.Now().UTC().Format("20060102")) + kind[1]
	out := &headerWriter{w: w, headers: func(header http.Header) {
		header.Set("Content-Type", kind[0])
		longWrite(w)
		header.Set("Content-Disposition", `attachment; filename="`+download+`"`)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Cache-Control", "no-store")
	}}
	buffered := bufio.NewWriterSize(out, 64<<10)
	err := s.backend.SQLExportQuery(r.Context(), conn, r.PostFormValue("sql"), format, buffered)
	switch {
	case err == nil:
	case (errors.Is(err, sqldb.ErrBadSQL) || errors.Is(err, sqldb.ErrForbidden)) && !out.started && buffered.Buffered() == 0:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case !out.started && buffered.Buffered() == 0:
		s.sqlFail(w, r, err, conn)
		return
	default:
		slog.Error("export aborted", "connection", conn, "error", err)
	}
	_ = buffered.Flush()
}

// sqlExport streams the rows the current grid filter selects. Exporting is
// reading, so it is allowed in read-only mode.
func (s *Server) sqlExport(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	format := r.URL.Query().Get("format")
	kind, ok := exportTypes[format]
	if !ok {
		http.Error(w, "unknown export format", http.StatusBadRequest)
		return
	}
	view := parseSQLView(r.URL.Query())
	request := sqldb.ReadRequest{Where: view.where, OrderBy: view.order, Sort: sortKeys(view), Match: view.match}
	download := safeName("datahelmsman", s.backend.ConnectionName(conn), schema, table, time.Now().UTC().Format("20060102")) + kind[1]
	out := &headerWriter{w: w, headers: func(header http.Header) {
		header.Set("Content-Type", kind[0])
		longWrite(w)
		header.Set("Content-Disposition", `attachment; filename="`+download+`"`)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Cache-Control", "no-store")
	}}
	buffered := bufio.NewWriterSize(out, 64<<10)
	err := s.backend.SQLExport(r.Context(), conn, schema, table, request, format, buffered)
	switch {
	case err == nil:
	case errors.Is(err, sqldb.ErrBadFilter) && !out.started && buffered.Buffered() == 0:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case !out.started && buffered.Buffered() == 0:
		s.sqlFail(w, r, err, conn)
		return
	default:
		// The download has begun; the status cannot change. Log it, the
		// truncated file is the visible mark.
		slog.Error("export aborted", "connection", conn, "error", err)
	}
	_ = buffered.Flush()
}
