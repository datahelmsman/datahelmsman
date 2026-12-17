package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/bsonfmt"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

type exportFormat int

const (
	exportLines exportFormat = iota
	exportArray
	exportCSV
)

// attachment builds Content-Disposition with an ASCII fallback name and the
// RFC 5987 UTF-8 form, so any collection name downloads under its own name.
func attachment(name string) string {
	fallback := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '/' {
			return '_'
		}
		return r
	}, name)
	return `attachment; filename="` + fallback + `"; filename*=UTF-8''` + url.PathEscape(name)
}

// maxCollectedExport bounds what the array and CSV formats hold in memory
// (they need every document before the first byte). The line format streams.
const maxCollectedExport = 256 << 20

var errExportTooLarge = errors.New("export too large")

// export streams the documents the collection view currently selects (all
// matches, not one page). The query parameters are the view's own.
func (s *Server) export(format exportFormat) http.HandlerFunc {
	extension, contentType := ".json", "application/json"
	if format == exportCSV {
		extension, contentType = ".csv", "text/csv"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
		values := r.URL.Query()
		request, _ := requestFromQuery(values)
		canonical := values.Get("canonical") == "on"

		started := false
		begin := func() {
			if started {
				return
			}
			started = true
			w.Header().Set("Content-Type", contentType)
			longWrite(w)
			w.Header().Set("Content-Disposition", attachment(collection+extension))
			w.Header().Set("X-Content-Type-Options", "nosniff")
		}

		var collected []bson.Raw
		var collectedBytes int64
		err := s.backend.Export(r.Context(), conn, database, collection, request, func(document bson.Raw) error {
			if format != exportLines {
				if collectedBytes += int64(len(document)); collectedBytes > maxCollectedExport {
					return errExportTooLarge
				}
				collected = append(collected, append(bson.Raw(nil), document...)) // the cursor reuses its buffer
				return nil
			}
			begin()
			line, err := bson.MarshalExtJSON(document, canonical, false)
			if err != nil {
				return err
			}
			_, err = w.Write(append(line, '\n'))
			return err
		})
		if err != nil {
			if started {
				// The status line is gone. Cut the response off instead of
				// ending it normally, so a truncated file cannot pass as complete.
				panic(http.ErrAbortHandler)
			}
			if errors.Is(err, errExportTooLarge) {
				http.Error(w, "The result is too large for this format; use the one-document-per-line export.", http.StatusRequestEntityTooLarge)
				return
			}
			if errors.Is(err, service.ErrBadQuery) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s.fail(w, r, err, conn, database)
			return
		}
		begin()

		switch format {
		case exportArray:
			_, _ = io.WriteString(w, "[")
			for index, document := range collected {
				text, err := bson.MarshalExtJSON(document, canonical, false)
				if err != nil {
					panic(http.ErrAbortHandler)
				}
				if index > 0 {
					_, _ = io.WriteString(w, ",")
				}
				_, _ = w.Write(text)
			}
			_, _ = io.WriteString(w, "]")
		case exportCSV:
			text, err := bsonfmt.CSVFlat(collected)
			if err != nil {
				panic(http.ErrAbortHandler)
			}
			_, _ = io.WriteString(w, text)
		}
	}
}

// importFile inserts the documents of an uploaded mongoexport-style file.
func (s *Server) importFile(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	back := s.collURL(conn, database, collection) + viewQuery(r)

	var (
		file     io.ReadCloser
		filename string
	)
	if storageConn := r.FormValue("storage_conn"); storageConn != "" {
		var err error
		if file, err = s.openFromStorage(r, storageConn, r.FormValue("storage_path")); err != nil {
			s.formError(w, r, http.StatusBadRequest, err.Error(), back)
			return
		}
		filename = r.FormValue("storage_path")
	} else {
		upload, header, err := r.FormFile("import-file")
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				s.formError(w, r, http.StatusRequestEntityTooLarge, "The file is too large (limit "+humanBytes(tooBig.Limit)+").", back)
				return
			}
			s.formError(w, r, http.StatusBadRequest, "Choose a file to import.", back)
			return
		}
		file, filename = upload, header.Filename
	}
	defer func() { _ = file.Close() }()
	if strings.HasSuffix(strings.ToLower(filename), ".csv") {
		s.formError(w, r, http.StatusBadRequest, "CSV cannot be imported (it does not keep types); use JSON from mongoexport or from this page's export.", back)
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, s.opts.MaxBodyBytes+1))
	if err == nil && int64(len(data)) > s.opts.MaxBodyBytes {
		s.formError(w, r, http.StatusRequestEntityTooLarge, "The file is too large (limit "+humanBytes(s.opts.MaxBodyBytes)+").", back)
		return
	}
	if err != nil {
		s.formError(w, r, http.StatusBadRequest, "Could not read the file.", back)
		return
	}
	inserted, err := s.backend.Import(r.Context(), conn, database, collection, data)
	s.finish(w, r, err, conn, database, collection, back, back, plural(inserted, "document")+" inserted")
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(count) + " " + noun + "s"
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return strconv.Itoa(int(n>>30)) + " GiB"
	case n >= 1<<20:
		return strconv.Itoa(int(n>>20)) + " MiB"
	}
	return strconv.Itoa(int(n)) + " bytes"
}
