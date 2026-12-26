package web

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/safeurl"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// storageChoices lists the storage connections the user can use for a select;
// forWriting leaves out read-only ones.
func (s *Server) storageChoices(r *http.Request, forWriting bool) []ui.Choice {
	if forWriting && s.opts.ReadOnly {
		return nil
	}
	var choices []ui.Choice
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		if !config.IsStorage(view.EffectiveKind()) || (forWriting && view.ReadOnly) {
			continue
		}
		choices = append(choices, ui.Choice{Value: view.ID, Label: view.Name + " (" + view.EffectiveKind() + ")"})
	}
	return choices
}

// usableStorage returns an error unless id is a storage connection the user
// may use.
func (s *Server) usableStorage(r *http.Request, id string) error {
	if s.opts.Accounts != nil && !s.backend.CanUse(s.principal(r), id) {
		return errors.New("unknown storage connection")
	}
	if !config.IsStorage(s.backend.ConnectionKind(id)) {
		return errors.New("that connection is not a storage")
	}
	return nil
}

// openFromStorage opens a file for an import. The message of the error is
// meant for the user.
func (s *Server) openFromStorage(r *http.Request, conn, file string) (io.ReadCloser, error) {
	if err := s.usableStorage(r, conn); err != nil {
		return nil, err
	}
	cleaned, err := storage.Clean(file)
	if err != nil || cleaned == "" {
		return nil, errors.New("enter the path of a file in the storage")
	}
	reader, size, err := s.backend.StorageOpen(r.Context(), conn, cleaned)
	if err != nil {
		slog.Error("open import file from storage", "connection", conn, "error", err)
		return nil, errors.New("could not open that file in the storage")
	}
	if size > s.opts.MaxBodyBytes {
		_ = reader.Close()
		return nil, errors.New("the file is too large (limit " + humanBytes(s.opts.MaxBodyBytes) + ")")
	}
	return reader, nil
}

// saveURL is the page that saves the export at source (a path below the
// connection, without the base URL) into a storage.
func (s *Server) saveURL(conn, source string) string {
	return s.connURL(conn) + "save-to-storage?source=" + url.QueryEscape(source)
}

// exportSuffixes are the endpoints that may be saved: read-only downloads.
var exportSuffixes = []string{"/export", "/expArr", "/expCsv", "/dump"}

// exportSource validates the source of a save request: a path below the
// connection that ends in an export endpoint.
func exportSource(conn, source string) (*url.URL, bool) {
	parsed, err := safeurl.Parse(source)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Fragment != "" {
		return nil, false
	}
	p := parsed.Path
	if !strings.HasPrefix(p, "/c/"+url.PathEscape(conn)+"/") && !strings.HasPrefix(p, "/c/"+conn+"/") {
		return nil, false
	}
	if strings.Contains(p, "..") || path.Clean(p) != p {
		return nil, false
	}
	for _, suffix := range exportSuffixes {
		if strings.HasSuffix(p, suffix) {
			return parsed, true
		}
	}
	return nil, false
}

func (s *Server) saveToStoragePage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	source := r.URL.Query().Get("source")
	if _, ok := exportSource(conn, source); !ok {
		http.Error(w, "bad source", http.StatusBadRequest)
		return
	}
	targets := s.storageChoices(r, true)
	if len(targets) == 0 {
		s.workspace(w, r, http.StatusOK, "Save to storage", elem.P(nil, elem.Text("There is no writable S3, SFTP or folder connection. Add one on the connections page.")))
		return
	}
	s.workspace(w, r, http.StatusOK, "Save to storage", ui.SaveToStorage(s.connURL(conn)+"save-to-storage", source, "the name of the download", targets))
}

// saveToStorage runs the export request and writes its output straight into
// the storage through a pipe, so nothing is spooled on this server.
func (s *Server) saveToStorage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	back := s.saveURL(conn, r.PostFormValue("source"))
	source, ok := exportSource(conn, r.PostFormValue("source"))
	if !ok {
		http.Error(w, "bad source", http.StatusBadRequest)
		return
	}
	target := r.PostFormValue("storage_conn")
	if err := s.usableStorage(r, target); err != nil {
		s.formError(w, r, http.StatusBadRequest, err.Error(), back)
		return
	}
	dir, err := storage.Clean(r.PostFormValue("path"))
	if err != nil {
		s.formError(w, r, http.StatusBadRequest, "That folder is not valid.", back)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name != "" && storage.ValidName(name) != nil {
		s.formError(w, r, http.StatusBadRequest, "That file name is not valid.", back)
		return
	}

	inner := r.Clone(r.Context())
	inner.Method, inner.URL, inner.Body, inner.PostForm, inner.Form, inner.MultipartForm = http.MethodGet, source, http.NoBody, nil, nil, nil
	inner.RequestURI, inner.ContentLength = source.RequestURI(), 0
	inner.Header = inner.Header.Clone()
	inner.Header.Del("Content-Type")
	inner.SetPathValue("conn", conn)
	capture := newCapture()
	go func() {
		s.app.ServeHTTP(capture, inner)
		capture.finish()
	}()

	status, header := capture.wait()
	if status != http.StatusOK {
		_ = capture.reader.CloseWithError(errors.New("export failed"))
		s.formError(w, r, http.StatusBadGateway, fmt.Sprintf("The export failed (status %d).", status), back)
		return
	}
	if name == "" {
		_, params, _ := mime.ParseMediaType(header.Get("Content-Disposition"))
		name = params["filename"]
	}
	if storage.ValidName(name) != nil {
		_ = capture.reader.CloseWithError(errors.New("no file name"))
		s.formError(w, r, http.StatusBadRequest, "Enter a file name.", back)
		return
	}
	err = s.backend.StoragePut(r.Context(), target, dir, name, capture.reader, -1, r.PostFormValue("replace") != "")
	_ = capture.reader.Close()
	if errors.Is(err, service.ErrAlreadyExists) {
		s.formError(w, r, http.StatusBadRequest, existsMessage(name), back)
		return
	}
	if err != nil {
		s.storageFinish(w, r, err, target, dir, "")
		return
	}
	s.redirectWithFlash(w, r, s.filesURL(target, dir), "Saved "+name+" to the storage.")
}

// capture is the ResponseWriter of the inner export request. The first write
// (or the end of the handler) reports status and headers; the body flows into
// a pipe.
type capture struct {
	header http.Header
	writer *io.PipeWriter
	reader *io.PipeReader

	once   sync.Once
	ready  chan struct{}
	status int
}

func newCapture() *capture {
	reader, writer := io.Pipe()
	return &capture{header: http.Header{}, reader: reader, writer: writer, ready: make(chan struct{})}
}

func (c *capture) Header() http.Header { return c.header }

func (c *capture) WriteHeader(status int) {
	c.once.Do(func() {
		c.status = status
		close(c.ready)
	})
}

func (c *capture) Write(p []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	return c.writer.Write(p)
}

// finish ends the body; a handler that wrote nothing reports 200 with an
// empty body.
func (c *capture) finish() {
	c.WriteHeader(http.StatusOK)
	_ = c.writer.Close()
}

func (c *capture) wait() (int, http.Header) {
	<-c.ready
	return c.status, c.header
}
