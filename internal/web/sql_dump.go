package web

import (
	"bufio"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func fileName(parts ...string) string { return safeName(parts...) + ".sql" }

func safeName(parts ...string) string {
	name := unsafeFileChars.ReplaceAllString(strings.Join(parts, "-"), "_")
	return strings.Trim(name, "._-")
}

// headerWriter sends the download headers with the first byte, so an error
// found before any output (unknown table, unreachable server) can still
// answer with a proper status.
type headerWriter struct {
	w       http.ResponseWriter
	headers func(http.Header)
	started bool
}

func (h *headerWriter) Write(data []byte) (int, error) {
	if !h.started {
		h.started = true
		h.headers(h.w.Header())
	}
	return h.w.Write(data)
}

// sqlDump streams a SQL script of one table or a whole database. Dumping is
// reading, so it is allowed in read-only mode.
func (s *Server) sqlDump(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	name := s.backend.ConnectionName(conn)
	request := sqldb.DumpRequest{Schema: schema, Table: table, Name: name}
	scope := "database"
	if table != "" {
		scope = schema + "." + table
	} else if schema := r.URL.Query().Get("schema"); schema != "" {
		request.Schema, scope = schema, schema
	}
	switch r.URL.Query().Get("mode") {
	case "schema":
		request.SchemaOnly = true
		scope += "-structure"
	case "data":
		request.DataOnly = true
		scope += "-data"
	}
	download := fileName("datahelmsman", name, scope, time.Now().UTC().Format("20060102"))
	out := &headerWriter{w: w, headers: func(header http.Header) {
		header.Set("Content-Type", "application/sql; charset=utf-8")
		longWrite(w)
		header.Set("Content-Disposition", `attachment; filename="`+download+`"`)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Cache-Control", "no-store")
	}}
	buffered := bufio.NewWriterSize(out, 64<<10)
	err := s.backend.SQLDump(r.Context(), conn, buffered, request)
	if err != nil && !out.started && buffered.Buffered() == 0 {
		s.sqlFail(w, r, err, conn)
		return
	}
	if err != nil {
		// The download has begun, so the status can no longer change. Leave a
		// visible mark: the script must not look complete.
		slog.Error("dump aborted", "connection", conn, "error", err)
		_, _ = io.WriteString(buffered, "\n-- ERROR: the dump was aborted and is incomplete. See the server log.\n")
	}
	_ = buffered.Flush()
}
