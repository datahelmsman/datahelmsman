package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// maxImportBytes bounds an uploaded CSV file.
const maxImportBytes = 64 << 20

func (s *Server) sqlImportForm(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	base := s.sqlTableURL(conn, schema, table)
	s.sqlPage(w, r, "Import · "+table, ui.SQLImportForm(base+"/import", schema, table, base, s.storageChoices(r, false)))
}

// sqlImport reads the uploaded file and inserts its rows. Problems with the
// file or its data are shown on the page (status 200, so htmx swaps them in).
func (s *Server) sqlImport(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		render(w, http.StatusOK, ui.FormError("The upload failed or is larger than "+strconv.Itoa(maxImportBytes>>20)+" MB.").Render())
		return
	}
	var file io.ReadCloser
	if r.FormValue("storage_conn") != "" {
		var err error
		if file, err = s.openFromStorage(r, r.FormValue("storage_conn"), r.FormValue("storage_path")); err != nil {
			render(w, http.StatusOK, ui.FormError(err.Error()).Render())
			return
		}
	} else {
		upload, _, err := r.FormFile("file")
		if err != nil {
			render(w, http.StatusOK, ui.FormError("Choose a CSV file.").Render())
			return
		}
		file = upload
	}
	defer func() { _ = file.Close() }()
	options := sqldb.ImportOptions{
		EmptyAsNull: r.FormValue("empty_null") == "on", DryRun: r.FormValue("dry_run") == "on", Delimiter: ',',
	}
	switch r.FormValue("delimiter") {
	case ";":
		options.Delimiter = ';'
	case "tab":
		options.Delimiter = '\t'
	}
	result, err := s.backend.SQLImportCSV(r.Context(), conn, schema, table, file, options)
	switch {
	case err == nil:
		message := strconv.Itoa(result.Rows) + " rows imported."
		if result.DryRun {
			message = "Dry run succeeded: " + strconv.Itoa(result.Rows) + " rows would be imported. Untick “Dry run” to import them."
		}
		render(w, http.StatusOK, elem.P(nil, elem.Text(message)).Render())
	case errors.Is(err, sqldb.ErrBadValue), errors.Is(err, sqldb.ErrNoPrimaryKey), errors.Is(err, sqldb.ErrReadOnly):
		render(w, http.StatusOK, ui.FormError(err.Error()).Render())
	default:
		s.sqlFail(w, r, err, conn)
	}
}
