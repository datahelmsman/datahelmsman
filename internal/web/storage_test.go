package web_test

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func storageBackend(writes *[]string, mutate func(*fakeBackend)) fakeBackend {
	backend := fakeBackend{
		writes:      writes,
		connections: []config.Connection{{ID: "files", Name: "files", Kind: config.KindSFTP, URI: "/srv"}, {ID: "ro", Name: "ro", Kind: config.KindSFTP, URI: "/srv", ReadOnly: true}},
		entries: []storage.Entry{
			{Name: "docs", Dir: true},
			{Name: "a<b>.txt", Size: 5, Modified: time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)},
		},
		fileBody: "hello world",
	}
	if mutate != nil {
		mutate(&backend)
	}
	return backend
}

func TestStorageListingShowsFilesNotTables(t *testing.T) {
	c := newClient(t, storageBackend(nil, nil), web.Options{})
	response, body := c.get("/c/files/")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"docs", "a&lt;b&gt;.txt", "2026-01-02 03:04", "5 bytes", "/c/files/files/upload", "/c/files/files/mkdir", "Download"} {
		if !strings.Contains(body, want) {
			t.Errorf("listing lacks %q", want)
		}
	}
	for _, forbidden := range []string{"Console", "Databases", "sql-nav", "<b>.txt"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("listing contains %q", forbidden)
		}
	}
	// A subdirectory is addressed by the path parameter.
	response, body = c.get("/c/files/files?path=docs")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "/c/files/files?path=docs%2Fdocs") && !strings.Contains(body, "path=docs%2Fdocs") {
		t.Errorf("entries are not addressed below the directory:\n%s", body)
	}
}

func TestStorageReadOnlyConnectionOffersNoChanges(t *testing.T) {
	c := newClient(t, storageBackend(nil, nil), web.Options{})
	_, body := c.get("/c/ro/")
	for _, forbidden := range []string{"files/upload", "files/mkdir", "Delete", "Rename"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("read-only listing offers %q", forbidden)
		}
	}
}

func TestStorageRejectsPathsOutsideTheRoot(t *testing.T) {
	c := newClient(t, storageBackend(nil, nil), web.Options{})
	for _, path := range []string{"/c/files/files?path=..", "/c/files/files?path=a/../../b", "/c/files/files/view?path=../etc/passwd", "/c/files/files/raw?path=x/..", "/c/files/filetree?path=.."} {
		response, _ := c.get(path)
		expectStatus(t, response, http.StatusBadRequest)
	}
}

func TestStoragePreviewAndDownload(t *testing.T) {
	c := newClient(t, storageBackend(nil, nil), web.Options{})
	response, body := c.get("/c/files/files/view?path=docs%2Fnotes.txt")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "hello world") || !strings.Contains(body, "dl=1") {
		t.Errorf("preview = %s", body)
	}

	response, body = c.get("/c/files/files/raw?path=docs%2Fnotes.txt&dl=1")
	expectStatus(t, response, http.StatusOK)
	if body != "hello world" || !strings.Contains(response.Header.Get("Content-Disposition"), `filename="notes.txt"`) ||
		response.Header.Get("X-Content-Type-Options") != "nosniff" || response.Header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("download headers = %v", response.Header)
	}

	// HTML and SVG are never served inline: they would run script here.
	for _, name := range []string{"page.html", "image.svg"} {
		response, _ = c.get("/c/files/files/raw?path=" + name)
		if response.Header.Get("Content-Type") != "application/octet-stream" || !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
			t.Errorf("%s served inline: %v", name, response.Header)
		}
	}
	response, _ = c.get("/c/files/files/raw?path=photo.png")
	if response.Header.Get("Content-Type") != "image/png" {
		t.Errorf("png content type = %q", response.Header.Get("Content-Type"))
	}
}

func TestStorageBinaryFileHasNoTextPreview(t *testing.T) {
	c := newClient(t, storageBackend(nil, func(b *fakeBackend) { b.fileBody = "\x00\x01\xff" }), web.Options{})
	_, body := c.get("/c/files/files/view?path=blob.bin")
	if !strings.Contains(body, "No preview") {
		t.Errorf("binary file shown as text: %s", body)
	}
}

func TestStorageWrites(t *testing.T) {
	var writes []string
	c := newClient(t, storageBackend(&writes, nil), web.Options{})
	headers := hxHeaders(t, c)

	response, _ := c.do(http.MethodPost, "/c/files/files/mkdir", headers, url.Values{"path": {"docs"}, "name": {"sub"}})
	expectStatus(t, response, http.StatusOK)
	response, _ = c.do(http.MethodPut, "/c/files/files?path=docs%2Fa.txt", headers, url.Values{"name": {"b.txt"}})
	expectStatus(t, response, http.StatusOK)
	response, _ = c.do(http.MethodDelete, "/c/files/files?path=docs%2Fb.txt", headers, nil)
	expectStatus(t, response, http.StatusOK)

	var form bytes.Buffer
	part := multipart.NewWriter(&form)
	_ = part.WriteField("path", "docs")
	file, _ := part.CreateFormFile("filefield", "up.txt")
	_, _ = file.Write([]byte("payload"))
	_ = part.Close()
	request, _ := http.NewRequest(http.MethodPost, c.server.URL+"/c/files/files/upload", &form)
	request.Header = headers.Clone()
	request.Header.Set("Content-Type", part.FormDataContentType())
	uploaded, err := c.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = uploaded.Body.Close()
	expectStatus(t, uploaded, http.StatusOK)

	want := []string{"stormkdir:files:docs:sub", "storrename:files:docs/a.txt:b.txt", "storrm:files:docs/b.txt", "storput:files:docs:up.txt:payload"}
	if strings.Join(writes, "|") != strings.Join(want, "|") {
		t.Errorf("writes = %v, want %v", writes, want)
	}
}

func TestStorageDeleteIsBlockedByNoDelete(t *testing.T) {
	var writes []string
	c := newClient(t, storageBackend(&writes, nil), web.Options{NoDelete: true})
	_, body := c.get("/c/files/")
	if strings.Contains(body, "Delete") {
		t.Error("delete offered although deletes are disabled")
	}
	c.do(http.MethodDelete, "/c/files/files?path=x", hxHeaders(t, c), nil)
	for _, write := range writes {
		if strings.HasPrefix(write, "storrm") {
			t.Errorf("delete went through: %v", writes)
		}
	}
}

func TestStorageErrors(t *testing.T) {
	c := newClient(t, storageBackend(nil, func(b *fakeBackend) { b.err = service.ErrStorageNotFound }), web.Options{})
	response, _ := c.get("/c/files/files/raw?path=gone.txt")
	expectStatus(t, response, http.StatusNotFound)
	response, _ = c.get("/c/files/files?path=gone")
	expectStatus(t, response, http.StatusFound) // up one level with a message

	c = newClient(t, storageBackend(nil, func(b *fakeBackend) { b.err = errors.New("dial tcp 10.1.1.1:22: refused") }), web.Options{})
	response, body := c.get("/c/files/")
	expectStatus(t, response, http.StatusBadGateway)
	if strings.Contains(body, "10.1.1.1") {
		t.Error("driver error leaked into the page")
	}
}

func TestStorageExplorerTree(t *testing.T) {
	c := newClient(t, storageBackend(nil, nil), web.Options{})
	response, body := c.get("/c/files/tree")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "docs") || !strings.Contains(body, "filetree?path=docs") || strings.Contains(body, "sql-tree") {
		t.Errorf("tree = %s", body)
	}
	response, body = c.get("/c/files/filetree?path=docs")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "docs%2Fdocs") {
		t.Errorf("subtree = %s", body)
	}
}

func sqlWithStorage(writes *[]string) fakeBackend {
	backend := sqlBackend()
	backend.writes = writes
	backend.connections = append(backend.connections,
		config.Connection{ID: "files", Name: "files", Kind: config.KindSFTP, URI: "/srv"},
		config.Connection{ID: "ro", Name: "ro", Kind: config.KindSFTP, URI: "/srv", ReadOnly: true})
	backend.fileBody = "id,name\n1,a\n"
	return backend
}

func TestSQLImportCanReadFromStorage(t *testing.T) {
	var writes []string
	c := newClient(t, sqlWithStorage(&writes), web.Options{})
	_, page := c.get("/c/lite/sql/main/users/import")
	if !strings.Contains(page, `name="storage_conn"`) || !strings.Contains(page, `name="storage_path"`) || strings.Contains(page, `required="true"`) {
		t.Errorf("import form lacks the storage source:\n%s", page)
	}

	_, body := uploadCSV(t, c, "/c/lite/sql/main/users/import", "", map[string]string{"storage_conn": "files", "storage_path": "in/users.csv", "dry_run": "on"})
	if !strings.Contains(body, "Dry run succeeded") {
		t.Fatalf("body = %s", body)
	}
	joined := strings.Join(writes, "\n")
	if !strings.Contains(joined, "storopen:files:in/users.csv") || !strings.Contains(joined, `"id,name\n1,a\n"`) {
		t.Errorf("writes = %v", writes)
	}

	// Not a storage, not a path, or an unreadable file: shown as a message.
	for _, fields := range []map[string]string{
		{"storage_conn": "lite", "storage_path": "x.csv"},
		{"storage_conn": "files", "storage_path": ""},
		{"storage_conn": "files", "storage_path": "../x.csv"},
	} {
		_, body = uploadCSV(t, c, "/c/lite/sql/main/users/import", "", fields)
		if !strings.Contains(body, `role="alert"`) {
			t.Errorf("%v: no message: %s", fields, body)
		}
	}
}

func TestSaveExportToStorage(t *testing.T) {
	var writes []string
	c := newClient(t, sqlWithStorage(&writes), web.Options{})
	_, page := c.get("/c/lite/sql/main/users")
	source := "/c/lite/sql/main/users/export?format=csv"
	if !strings.Contains(page, "save-to-storage?source="+url.QueryEscape(source)) {
		t.Fatalf("table page has no save link:\n%s", page)
	}

	response, form := c.get("/c/lite/save-to-storage?source=" + url.QueryEscape(source))
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(form, "files (sftp)") || strings.Contains(form, ">ro (sftp)<") {
		t.Errorf("targets should list writable storages only:\n%s", form)
	}

	response, _ = c.do(http.MethodPost, "/c/lite/save-to-storage", hxHeaders(t, c), url.Values{
		"source": {source}, "storage_conn": {"files"}, "path": {"out"}, "name": {""},
	})
	expectStatus(t, response, http.StatusOK)
	joined := strings.Join(writes, "\n")
	if !strings.Contains(joined, "storput:files:out:datahelmsman-lite-main-users-") || !strings.Contains(joined, ".csv:id\n1\n") {
		t.Errorf("export not written to the storage: %v", writes)
	}

	// An explicit name wins.
	writes = nil
	c.do(http.MethodPost, "/c/lite/save-to-storage", hxHeaders(t, c), url.Values{"source": {source}, "storage_conn": {"files"}, "name": {"mine.csv"}})
	if !strings.Contains(strings.Join(writes, "\n"), "storput:files::mine.csv:id\n1\n") {
		t.Errorf("writes = %v", writes)
	}
}

func TestSaveExportRefusesBadSourcesAndTargets(t *testing.T) {
	var writes []string
	c := newClient(t, sqlWithStorage(&writes), web.Options{})
	for _, source := range []string{
		"https://evil.example/c/lite/export", "/c/other/sql/main/users/export", "/c/lite/sql/main/users", "/c/lite/../x/export",
		"/c/lite/console", "//evil.example/c/lite/export",
	} {
		response, _ := c.do(http.MethodPost, "/c/lite/save-to-storage", hxHeaders(t, c), url.Values{"source": {source}, "storage_conn": {"files"}, "name": {"x"}})
		expectStatus(t, response, http.StatusBadRequest)
	}
	good := "/c/lite/sql/main/users/export?format=csv"
	for _, target := range []string{"lite", "ro-missing", ""} {
		response, body := c.do(http.MethodPost, "/c/lite/save-to-storage", hxHeaders(t, c), url.Values{"source": {good}, "storage_conn": {target}, "name": {"x"}})
		expectStatus(t, response, http.StatusBadRequest)
		if !strings.Contains(body, `role="alert"`) {
			t.Errorf("target %q: no message", target)
		}
	}
	for _, write := range writes {
		if strings.HasPrefix(write, "storput") {
			t.Errorf("a refused request wrote to the storage: %v", writes)
		}
	}
}

func TestSaveExportReportsAFailingExport(t *testing.T) {
	backend := sqlWithStorage(nil)
	backend.err = errors.New("boom")
	c := newClient(t, backend, web.Options{})
	response, body := c.do(http.MethodPost, "/c/lite/save-to-storage", hxHeaders(t, c), url.Values{
		"source": {"/c/lite/sql/main/users/export?format=csv"}, "storage_conn": {"files"}, "name": {"x.csv"}})
	if response.StatusCode < 400 || !strings.Contains(body, `role="alert"`) {
		t.Errorf("status %d, body %s", response.StatusCode, body)
	}
}

func TestMongoImportAndExportsUseStorage(t *testing.T) {
	var writes []string
	backend := fakeBackend{writes: &writes, imported: 1, fileBody: "{\"a\":1}\n",
		connections: []config.Connection{{ID: "dev", Name: "dev", URI: "mongodb://h"}, {ID: "files", Name: "files", Kind: config.KindSFTP, URI: "/srv"}}}
	c := newClient(t, backend, web.Options{})

	_, page := c.get("/c/dev/db/app/things")
	if !strings.Contains(page, `name="storage_conn"`) || !strings.Contains(page, "save-to-storage?source=%2Fc%2Fdev%2Fdb%2Fapp%2Fthings%2Fexport") {
		t.Errorf("collection page lacks the storage options:\n%s", page)
	}

	var form bytes.Buffer
	part := multipart.NewWriter(&form)
	_ = part.WriteField("storage_conn", "files")
	_ = part.WriteField("storage_path", "dumps/things.json")
	_ = part.Close()
	request, _ := http.NewRequest(http.MethodPost, c.server.URL+"/c/dev/db/app/things/import", &form)
	request.Header = hxHeaders(t, c).Clone()
	request.Header.Set("Content-Type", part.FormDataContentType())
	response, err := c.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	expectStatus(t, response, http.StatusOK)
	if got := strings.Join(writes, "|"); !strings.Contains(got, "storopen:files:dumps/things.json") || !strings.Contains(got, "import:{\"a\":1}\n") {
		t.Errorf("writes = %v", writes)
	}
}
