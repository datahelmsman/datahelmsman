package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) bucketURL(conn, database, bucket string) string {
	return s.url("c/" + url.PathEscape(conn) + "/gridfs/" + url.PathEscape(database) + "/" + url.PathEscape(bucket))
}

// bucketControls lists a database's buckets and, unless read-only, the form
// that creates one.
func (s *Server) bucketControls(r *http.Request, conn, database string) []ui.Link {
	names, err := s.backend.GridFSBuckets(r.Context(), conn, database)
	if err != nil {
		return nil
	}
	links := make([]ui.Link, 0, len(names))
	for _, name := range names {
		links = append(links, ui.Link{Label: name, URL: s.bucketURL(conn, database, name)})
	}
	return links
}

func (s *Server) gridfsFail(w http.ResponseWriter, r *http.Request, err error, conn, database string) {
	switch {
	case errors.Is(err, service.ErrBucketNotFound):
		s.redirectWithFlash(w, r, s.dbURL(conn, database), "Bucket not found!")
	case errors.Is(err, service.ErrFileNotFound):
		s.redirectWithFlash(w, r, s.bucketURL(conn, database, r.PathValue("bucket")), "File not found!")
	default:
		s.fail(w, r, err, conn, database)
	}
}

func (s *Server) bucket(w http.ResponseWriter, r *http.Request) {
	conn, database, bucket := r.PathValue("conn"), r.PathValue("db"), r.PathValue("bucket")
	skip, _ := strconv.ParseInt(r.URL.Query().Get("skip"), 10, 64)
	listing, err := s.backend.GridFSFiles(r.Context(), conn, database, bucket, skip)
	if err != nil {
		s.gridfsFail(w, r, err, conn, database)
		return
	}
	here := s.bucketURL(conn, database, bucket)
	page := ui.BucketPage{
		Crumbs: s.crumbs(conn, database, ""), Name: bucket, Count: listing.Count, Skip: listing.Skip,
		AvgChunk: humanBytes(listing.AvgChunkSize), TotalSize: humanBytes(listing.TotalSize),
	}
	if listing.Skip > 0 {
		page.PrevURL = here + "?skip=" + strconv.FormatInt(max(listing.Skip-listing.Limit, 0), 10)
	}
	if listing.Skip+int64(len(listing.Files)) < listing.Count {
		page.NextURL = here + "?skip=" + strconv.FormatInt(listing.Skip+listing.Limit, 10)
	}
	for _, file := range listing.Files {
		row := ui.FileRow{
			Name: file.Name, ContentType: file.ContentType, Size: humanBytes(file.Length), Metadata: file.Metadata,
			Download: here + "/" + url.PathEscape(file.ID),
		}
		if !file.UploadDate.IsZero() {
			row.Date = file.UploadDate.UTC().Format(time.RFC3339)
		}
		if !s.opts.ReadOnly && !s.opts.NoDelete {
			row.DeleteAction = row.Download
		}
		page.Rows = append(page.Rows, row)
	}
	if !s.opts.ReadOnly {
		page.UploadAction = here
		if !s.opts.NoDelete {
			page.DropAction = here
		}
	}
	s.workspace(w, r, http.StatusOK, bucket, ui.Bucket(page))
}

func (s *Server) gridfsDownload(w http.ResponseWriter, r *http.Request) {
	conn, database, bucket := r.PathValue("conn"), r.PathValue("db"), r.PathValue("bucket")
	started := false
	err := s.backend.GridFSDownload(r.Context(), conn, database, bucket, r.PathValue("id"), func(file service.GridFSFile) {
		started = true
		contentType := file.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
		longWrite(w)
		w.Header().Set("Content-Disposition", attachment(file.Name))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.FormatInt(file.Length, 10))
	}, w)
	switch {
	case err == nil:
	case started:
		// Headers are out; all that is left is to stop the response.
		slog.Error("gridfs download failed", "path", r.URL.Path, "error", err)
	case isUserError(err):
		http.Error(w, "bad file id", http.StatusBadRequest)
	default:
		s.gridfsFail(w, r, err, conn, database)
	}
}

func (s *Server) gridfsUpload(w http.ResponseWriter, r *http.Request) {
	conn, database, bucket := r.PathValue("conn"), r.PathValue("db"), r.PathValue("bucket")
	here := s.bucketURL(conn, database, bucket)
	file, header, err := r.FormFile("filefield")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.formError(w, r, http.StatusRequestEntityTooLarge, "The file is too large (limit "+humanBytes(tooBig.Limit)+").", here)
			return
		}
		s.formError(w, r, http.StatusBadRequest, "Choose a file to upload.", here)
		return
	}
	defer func() { _ = file.Close() }()
	err = s.backend.GridFSUpload(r.Context(), conn, database, bucket, header.Filename, header.Header.Get("Content-Type"), file)
	s.gridfsFinish(w, r, err, conn, database, here, "File uploaded!")
}

func (s *Server) gridfsDelete(w http.ResponseWriter, r *http.Request) {
	conn, database, bucket := r.PathValue("conn"), r.PathValue("db"), r.PathValue("bucket")
	err := s.backend.GridFSDelete(r.Context(), conn, database, bucket, r.PathValue("id"))
	s.gridfsFinish(w, r, err, conn, database, s.bucketURL(conn, database, bucket), "File deleted!")
}

func (s *Server) createBucket(w http.ResponseWriter, r *http.Request) {
	conn, database := r.PathValue("conn"), r.PathValue("db")
	name := r.PostFormValue("bucket")
	err := s.backend.CreateBucket(r.Context(), conn, database, name)
	s.gridfsFinish(w, r, err, conn, database, s.bucketURL(conn, database, name), "Bucket created!")
}

func (s *Server) dropBucket(w http.ResponseWriter, r *http.Request) {
	conn, database, bucket := r.PathValue("conn"), r.PathValue("db"), r.PathValue("bucket")
	err := s.backend.DropBucket(r.Context(), conn, database, bucket)
	s.gridfsFinish(w, r, err, conn, database, s.dbURL(conn, database), "Bucket deleted!")
}

// gridfsFinish is finish for bucket requests, where a missing file or bucket
// is not a missing collection.
func (s *Server) gridfsFinish(w http.ResponseWriter, r *http.Request, err error, conn, database, success, message string) {
	if errors.Is(err, service.ErrBucketNotFound) || errors.Is(err, service.ErrFileNotFound) {
		s.gridfsFail(w, r, err, conn, database)
		return
	}
	s.finish(w, r, err, conn, database, "", success, s.dbURL(conn, database), message)
}

func (s *Server) createBucketAction(conn, database string) string {
	if s.opts.ReadOnly {
		return ""
	}
	return s.url("c/" + url.PathEscape(conn) + "/gridfs/" + url.PathEscape(database))
}
