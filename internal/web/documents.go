package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/datahelmsman/datahelmsman/internal/bsonfmt"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// writable enforces read-only and no-delete mode for the wrapped handler.
func (s *Server) writable(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case s.opts.ReadOnly:
			s.redirectWithFlash(w, r, s.url("/"), "Application is running in read-only mode!")
		case s.opts.NoDelete && r.Method == http.MethodDelete:
			s.redirectWithFlash(w, r, s.url("/"), "Delete operations are not permitted!")
		default:
			next(w, r)
		}
	}
}

// removes guards a route that deletes data whatever its method: in no-delete
// mode it is refused like a DELETE request, read-only mode refuses it as
// every write does.
func (s *Server) removes(next http.HandlerFunc) http.HandlerFunc {
	return s.writable(func(w http.ResponseWriter, r *http.Request) {
		if s.opts.NoDelete {
			s.redirectWithFlash(w, r, s.url("/"), "Delete operations are not permitted!")
			return
		}
		next(w, r)
	})
}

// redirect sends the browser to target. htmx requests get HX-Redirect so the
// whole page navigates instead of swapping the redirected page into a fragment.
// Targets are built from the configured base and validated path values only.
func (s *Server) redirect(w http.ResponseWriter, r *http.Request, target string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) redirectWithFlash(w http.ResponseWriter, r *http.Request, target, message string) {
	s.sessions.setFlash(s.sessions.get(w, r), message)
	s.redirect(w, r, target)
}

// formError reports a failed form submission: as a fragment for htmx, as a
// flash message plus redirect back otherwise.
func (s *Server) formError(w http.ResponseWriter, r *http.Request, status int, message, back string) {
	if r.Header.Get("HX-Request") == "true" {
		render(w, status, ui.FormError(message).Render())
		return
	}
	s.redirectWithFlash(w, r, back, message)
}

// viewQuery is the collection view's query string, carried through document
// pages so saving or deleting returns to the same filter, sort and page.
func viewQuery(r *http.Request) string {
	if r.URL.RawQuery == "" {
		return ""
	}
	return "?" + r.URL.RawQuery
}

func (s *Server) document(w http.ResponseWriter, r *http.Request) {
	conn, database, collection, id := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll"), r.PathValue("id")
	document, err := s.backend.Document(r.Context(), conn, database, collection, id)
	back := s.collURL(conn, database, collection) + viewQuery(r)
	switch {
	case errors.Is(err, service.ErrDocumentNotFound):
		s.redirectWithFlash(w, r, s.collURL(conn, database, collection), "Document not found!")
		return
	case errors.Is(err, service.ErrBadDocument):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		s.fail(w, r, err, conn, database)
		return
	}

	text, format, err := service.EditText(document)
	page := ui.DocumentPage{
		Crumbs:    s.crumbs(conn, database, collection),
		Text:      text,
		Format:    format,
		Revision:  service.Revision(document),
		Action:    s.collURL(conn, database, collection) + "/" + url.PathEscape(id) + viewQuery(r),
		BackURL:   back,
		ReadOnly:  s.opts.ReadOnly,
		CanDelete: !s.opts.NoDelete,
	}
	if errors.Is(err, service.ErrNotEditable) {
		page.ReadOnly = true
		page.Notice = "This document cannot be edited safely: no text format reproduces it exactly."
	} else if err != nil {
		s.fail(w, r, err, conn, database)
		return
	}
	display := "document"
	if value, lookupErr := document.LookupErr("_id"); lookupErr == nil {
		display = bsonfmt.FormatValue(value, 200)
	}
	verb := "Editing"
	if page.ReadOnly {
		verb = "Viewing"
	}
	page.Title = verb + " Document: " + display
	s.workspace(w, r, http.StatusOK, display, ui.Document(page))
}

func (s *Server) addDocument(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	target := s.collURL(conn, database, collection) + viewQuery(r)
	err := s.backend.AddDocument(r.Context(), conn, database, collection, r.PostFormValue("document"))
	s.finishWrite(w, r, err, conn, database, target, target, "Document added!")
}

func (s *Server) updateDocument(w http.ResponseWriter, r *http.Request) {
	conn, database, collection, id := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll"), r.PathValue("id")
	err := s.backend.UpdateDocument(r.Context(), conn, database, collection, id, r.PostFormValue("document"), r.PostFormValue("format"), r.PostFormValue("revision"))
	back := s.collURL(conn, database, collection) + "/" + url.PathEscape(id) + viewQuery(r)
	s.finishWrite(w, r, err, conn, database, s.collURL(conn, database, collection)+viewQuery(r), back, "Document updated!")
}

func (s *Server) deleteDocument(w http.ResponseWriter, r *http.Request) {
	conn, database, collection, id := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll"), r.PathValue("id")
	err := s.backend.DeleteDocument(r.Context(), conn, database, collection, id)
	target := s.collURL(conn, database, collection) + viewQuery(r)
	s.finishWrite(w, r, err, conn, database, target, target, "Document deleted!")
}

// finishWrite turns the result of a write into a redirect or an error.
func (s *Server) finishWrite(w http.ResponseWriter, r *http.Request, err error, conn, database, success, back, message string) {
	s.finish(w, r, err, conn, database, r.PathValue("coll"), success, back, message)
}

// finish reports the result of a data-changing request: success redirects with
// a flash message; input and policy errors are shown to the user (as a
// fragment for htmx); a vanished target redirects up; anything else is a
// gateway error.
func (s *Server) finish(w http.ResponseWriter, r *http.Request, err error, conn, database, collection, success, back, message string) {
	switch {
	case err == nil:
		s.redirectWithFlash(w, r, success, message)
	case errors.Is(err, service.ErrConflict):
		s.formError(w, r, http.StatusConflict, err.Error()+". Reload the page to see the current version; your text is still in the box above.", back)
	case errors.Is(err, service.ErrReadOnlyConnection), errors.Is(err, service.ErrNoDelete), errors.Is(err, service.ErrNotAllowed):
		s.formError(w, r, http.StatusForbidden, err.Error(), back)
	case isUserError(err):
		s.formError(w, r, http.StatusBadRequest, err.Error(), back)
	case errors.Is(err, service.ErrDocumentNotFound):
		s.redirectWithFlash(w, r, s.collURL(conn, database, collection), "Document not found!")
	default:
		s.fail(w, r, err, conn, database)
	}
}

// isUserError reports errors caused by what the user typed or chose.
func isUserError(err error) bool {
	for _, target := range []error{service.ErrBadDocument, service.ErrBadQuery, service.ErrBadName, service.ErrAlreadyExists, service.ErrSameTarget, service.ErrBadConnection, service.ErrConnectionFixed} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
