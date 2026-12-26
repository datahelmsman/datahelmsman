package web

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

const (
	// listLimit caps the entries shown per directory, previewLimit the bytes
	// read for a text preview.
	listLimit    = 1000
	previewLimit = 256 << 10
)

func (s *Server) filesURL(conn, dir string) string {
	return s.connURL(conn) + "files?path=" + url.QueryEscape(dir)
}

func (s *Server) fileURL(conn, kind, file string) string {
	return s.connURL(conn) + "files/" + kind + "?path=" + url.QueryEscape(file)
}

// connReadOnly reports whether changes to the connection are refused.
func (s *Server) connReadOnly(r *http.Request, conn string) bool {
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

// storageKind names the storage for display.
func (s *Server) storageKind(conn string) string {
	if s.backend.ConnectionKind(conn) == "s3" {
		return "S3"
	}
	return "SFTP"
}

// storageCrumbs links every part of a path.
func (s *Server) storageCrumbs(conn, p string) []ui.Link {
	links := []ui.Link{{Label: "Connections", URL: s.url("/"), Page: true}, {Label: s.backend.ConnectionName(conn), URL: s.connURL(conn)}}
	acc := ""
	for _, part := range strings.Split(p, "/") {
		if part == "" {
			continue
		}
		acc = storage.Join(acc, part)
		links = append(links, ui.Link{Label: part, URL: s.filesURL(conn, acc)})
	}
	return links
}

// storagePathParam reads and cleans a path parameter.
func storagePathParam(value string) (string, bool) {
	cleaned, err := storage.Clean(value)
	return cleaned, err == nil
}

func (s *Server) filesPage(w http.ResponseWriter, r *http.Request) {
	dir, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	s.renderFiles(w, r, r.PathValue("conn"), dir)
}

// renderFiles shows one directory.
func (s *Server) renderFiles(w http.ResponseWriter, r *http.Request, conn, dir string) {
	entries, err := s.backend.StorageList(r.Context(), conn, dir)
	if errors.Is(err, service.ErrStorageNotFound) && dir != "" {
		s.redirectWithFlash(w, r, s.filesURL(conn, storage.Parent(dir)), "That directory no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	page := ui.StoragePage{Crumbs: ui.Breadcrumbs(s.storageCrumbs(conn, dir)...), Title: "/" + dir, Kind: s.storageKind(conn), Path: dir}
	if len(entries) > listLimit {
		entries, page.Truncated = entries[:listLimit], true
	}
	readOnly := s.connReadOnly(r, conn)
	canCopy := len(s.storageChoices(r, true)) > 0
	if canCopy && dir != "" {
		page.CopyURL = s.fileURL(conn, "copy", dir)
	}
	canDelete := !readOnly && !s.opts.NoDelete
	for _, entry := range entries {
		full := storage.Join(dir, entry.Name)
		row := ui.StorageRow{Name: entry.Name, Dir: entry.Dir}
		if entry.Dir {
			row.OpenURL = s.filesURL(conn, full)
		} else {
			row.OpenURL, row.DownloadURL, row.Size = s.fileURL(conn, "view", full), s.fileURL(conn, "raw", full)+"&dl=1", humanBytes(entry.Size)
		}
		if !entry.Modified.IsZero() {
			row.Modified = entry.Modified.UTC().Format("2006-01-02 15:04")
		}
		if canCopy {
			row.CopyURL = s.fileURL(conn, "copy", full)
		}
		target := s.connURL(conn) + "files?path=" + url.QueryEscape(full)
		if !readOnly && (!entry.Dir || s.backend.ConnectionKind(conn) != "s3") { // S3 cannot rename prefixes or buckets
			row.RenameAction = target
		}
		if canDelete {
			row.DeleteAction = target
		}
		page.Rows = append(page.Rows, row)
	}
	if !readOnly && (dir != "" || s.backend.ConnectionKind(conn) != "s3") { // S3 cannot hold files beside its buckets
		page.UploadAction = s.connURL(conn) + "files/upload"
	}
	if !readOnly {
		page.MkdirAction = s.connURL(conn) + "files/mkdir"
	}
	s.workspace(w, r, http.StatusOK, "/"+dir, ui.StorageBrowser(page))
}

// fileKind tells what the preview can show.
func previewImage(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

func (s *Server) fileView(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	file, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok || file == "" {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	reader, size, err := s.backend.StorageOpen(r.Context(), conn, file)
	if errors.Is(err, service.ErrStorageNotFound) {
		s.redirectWithFlash(w, r, s.filesURL(conn, storage.Parent(file)), "That file no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	defer func() { _ = reader.Close() }()
	name := storage.Base(file)
	page := ui.StorageFilePage{
		Crumbs: ui.Breadcrumbs(s.storageCrumbs(conn, file)...), Name: name, Size: humanBytes(size),
		DownloadURL: s.fileURL(conn, "raw", file) + "&dl=1",
	}
	if len(s.storageChoices(r, true)) > 0 {
		page.CopyURL = s.fileURL(conn, "copy", file)
	}
	if previewImage(name) {
		page.ImageURL = s.fileURL(conn, "raw", file)
	} else {
		head, err := io.ReadAll(io.LimitReader(reader, previewLimit+1))
		if err != nil {
			s.fail(w, r, err, conn, "")
			return
		}
		if page.Cut = len(head) > previewLimit; page.Cut {
			head = head[:previewLimit]
			for len(head) > 0 && !utf8.Valid(head) { // do not cut a character in half
				head = head[:len(head)-1]
			}
		}
		if utf8.Valid(head) && !strings.ContainsRune(string(head), 0) {
			page.Text = string(head)
		}
	}
	if !s.connReadOnly(r, conn) && !s.opts.NoDelete {
		page.DeleteAction = s.connURL(conn) + "files?path=" + url.QueryEscape(file)
	}
	s.workspace(w, r, http.StatusOK, name, ui.StorageFile(page))
}

// fileRaw streams a file. Only a few image types are shown inline; anything
// else, HTML and SVG included, is a download, so a stored file cannot run
// script in the application's origin.
func (s *Server) fileRaw(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	file, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok || file == "" {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	reader, size, err := s.backend.StorageOpen(r.Context(), conn, file)
	if errors.Is(err, service.ErrStorageNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	defer func() { _ = reader.Close() }()
	name := storage.Base(file)
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if r.URL.Query().Get("dl") == "" && previewImage(name) {
		header.Set("Content-Type", mime.TypeByExtension(strings.ToLower(path.Ext(name))))
	} else {
		header.Set("Content-Type", "application/octet-stream")
		longWrite(w)
		header.Set("Content-Disposition", attachment(name))
	}
	if size >= 0 {
		header.Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if _, err := io.Copy(w, reader); err != nil {
		slog.Error("file download failed", "path", r.URL.Path, "error", err)
	}
}

// fileTree is the explorer's content below a directory.
func (s *Server) fileTree(w http.ResponseWriter, r *http.Request) {
	dir, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	s.storageTree(w, r, r.PathValue("conn"), dir)
}

func (s *Server) storageTree(w http.ResponseWriter, r *http.Request, conn, dir string) {
	entries, err := s.backend.StorageList(r.Context(), conn, dir)
	if err != nil {
		s.treeFail(w, err, conn)
		return
	}
	truncated := len(entries) > 200
	if truncated {
		entries = entries[:200]
	}
	nodes := make([]ui.StorageTreeNode, 0, len(entries))
	for _, entry := range entries {
		full := storage.Join(dir, entry.Name)
		node := ui.StorageTreeNode{Name: entry.Name, Dir: entry.Dir}
		if entry.Dir {
			node.OpenURL = s.filesURL(conn, full)
			node.TreeURL = s.connURL(conn) + "filetree?path=" + url.QueryEscape(full)
		} else {
			node.OpenURL = s.fileURL(conn, "view", full)
		}
		nodes = append(nodes, node)
	}
	root := ""
	if dir == "" {
		root = s.connURL(conn) // the connection page lists the root
	}
	render(w, http.StatusOK, ui.StorageTree(root, nodes, truncated).Render())
}

// storageTab gives directories and files a tab each, keyed by their path.
func (s *Server) storageTab(r *http.Request, conn string) (ui.Tab, bool) {
	prefix := strings.TrimSuffix(s.connURL(conn), "/") + "/files"
	rest, ok := strings.CutPrefix(r.URL.Path, prefix)
	if !ok || (rest != "" && rest != "/view") {
		return ui.Tab{}, false
	}
	target, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok {
		return ui.Tab{}, false
	}
	tab := ui.Tab{Key: r.URL.RequestURI(), URL: r.URL.RequestURI(), Hint: "/" + target, Icon: "folder"}
	tab.Title = storage.Base(target)
	if tab.Title == "" {
		tab.Title = "/"
	}
	if rest == "/view" {
		tab.Icon = "text"
	}
	return tab, true
}

func (s *Server) fileCopyPage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	source, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	targets := s.storageChoices(r, true)
	if len(targets) == 0 {
		s.workspace(w, r, http.StatusOK, "Copy", elem.P(nil, elem.Text("There is no writable S3, SFTP or folder connection to copy to.")))
		return
	}
	s.workspace(w, r, http.StatusOK, "Copy", ui.CopyFiles(ui.Breadcrumbs(s.storageCrumbs(conn, source)...), s.fileURL(conn, "copy", source), "/"+source, targets))
}

func (s *Server) fileCopy(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	source, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	back := s.fileURL(conn, "copy", source)
	request := service.FileCopyRequest{
		SourceConn: conn, SourcePath: source,
		DestConn: r.PostFormValue("dest_conn"), DestDir: strings.TrimSpace(r.PostFormValue("dest_dir")),
		Overwrite: r.PostFormValue("replace") != "", Owner: s.principal(r).ID,
	}
	if err := s.usableStorage(r, request.DestConn); err != nil {
		s.formError(w, r, http.StatusBadRequest, err.Error(), back)
		return
	}
	_, err := s.backend.StartFileCopy(r.Context(), request)
	if errors.Is(err, service.ErrStorageNotFound) {
		s.formError(w, r, http.StatusNotFound, "What you want to copy no longer exists.", back)
		return
	}
	s.finish(w, r, err, conn, "", "", s.url("tasks"), back, "Copy started.")
}

// storageFinish reports the result of a change; a vanished target goes up.
func (s *Server) storageFinish(w http.ResponseWriter, r *http.Request, err error, conn, dir, message string) {
	here := s.filesURL(conn, dir)
	if errors.Is(err, service.ErrStorageNotFound) {
		s.redirectWithFlash(w, r, here, "That file or directory no longer exists.")
		return
	}
	s.finish(w, r, err, conn, "", "", here, here, message)
}

// existsMessage tells how to overwrite a file on purpose.
func existsMessage(name string) string {
	return name + " already exists. Tick “replace an existing file” to overwrite it."
}

func (s *Server) fileUpload(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	dir, ok := storagePathParam(r.PostFormValue("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("filefield")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.formError(w, r, http.StatusRequestEntityTooLarge, "The file is too large (limit "+humanBytes(tooBig.Limit)+").", s.filesURL(conn, dir))
			return
		}
		s.formError(w, r, http.StatusBadRequest, "Choose a file to upload.", s.filesURL(conn, dir))
		return
	}
	defer func() { _ = file.Close() }()
	err = s.backend.StoragePut(r.Context(), conn, dir, header.Filename, file, header.Size, r.PostFormValue("replace") != "")
	if errors.Is(err, service.ErrAlreadyExists) {
		s.formError(w, r, http.StatusBadRequest, existsMessage(header.Filename), s.filesURL(conn, dir))
		return
	}
	s.storageFinish(w, r, err, conn, dir, "File uploaded!")
}

func (s *Server) fileMkdir(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	dir, ok := storagePathParam(r.PostFormValue("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	err := s.backend.StorageMkdir(r.Context(), conn, dir, strings.TrimSpace(r.PostFormValue("name")))
	s.storageFinish(w, r, err, conn, dir, "Folder created!")
}

func (s *Server) fileRename(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	target, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok || target == "" {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	err := s.backend.StorageRename(r.Context(), conn, target, strings.TrimSpace(r.PostFormValue("name")))
	s.storageFinish(w, r, err, conn, storage.Parent(target), "Renamed!")
}

func (s *Server) fileDelete(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	target, ok := storagePathParam(r.URL.Query().Get("path"))
	if !ok || target == "" {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	err := s.backend.StorageRemove(r.Context(), conn, target)
	s.storageFinish(w, r, err, conn, storage.Parent(target), "Deleted!")
}
