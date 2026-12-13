package web_test

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func uploadFile(t *testing.T, c *client, path, filename, contentType, content string, headers http.Header) (*http.Response, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="filefield"; filename=%q`, filename)},
		"Content-Type":        {contentType},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, content)
	_ = form.Close()
	request, err := http.NewRequest(http.MethodPost, c.server.URL+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	for key, values := range headers {
		request.Header[key] = values
	}
	response, err := c.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	text, _ := io.ReadAll(response.Body)
	return response, string(text)
}

func TestDatabasePageListsBuckets(t *testing.T) {
	c := newClient(t, fakeBackend{collections: []string{"fs.files", "fs.chunks"}, buckets: []string{"fs"}}, web.Options{})
	_, body := c.get("/c/dev/db/app")
	for _, want := range []string{`href="/c/dev/gridfs/app/fs"`, "Create bucket"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}

func TestBucketListingShowsContentTypeButNoMetadataValue(t *testing.T) {
	listing := service.GridFSListing{
		Count: 1, Limit: 10, AvgChunkSize: 261120, TotalSize: 12,
		Files: []service.GridFSFile{{
			ID: `{"$oid":"64b000000000000000000001"}`, Name: "a b.txt", ContentType: "text/plain", Length: 12,
			UploadDate: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
		}},
	}
	c := newClient(t, fakeBackend{listing: listing}, web.Options{})
	_, body := c.get("/c/dev/gridfs/app/fs")
	for _, want := range []string{"a b.txt", "text/plain", "contentType", "2024-01-02T03:04:05Z", "12 bytes in total", `name="filefield"`, "Delete bucket", "/c/dev/gridfs/app/fs/%7B%22$oid%22"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}

func TestBucketListingPaging(t *testing.T) {
	listing := service.GridFSListing{Count: 25, Skip: 10, Limit: 10, Files: make([]service.GridFSFile, 10)}
	c := newClient(t, fakeBackend{listing: listing}, web.Options{})
	_, body := c.get("/c/dev/gridfs/app/fs?skip=10")
	for _, want := range []string{`href="/c/dev/gridfs/app/fs?skip=0"`, `href="/c/dev/gridfs/app/fs?skip=20"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}

func TestBucketReadOnlyHidesControls(t *testing.T) {
	c := newClient(t, fakeBackend{listing: service.GridFSListing{Files: []service.GridFSFile{{ID: "1", Name: "x"}}}}, web.Options{ReadOnly: true})
	_, body := c.get("/c/dev/gridfs/app/fs")
	for _, bad := range []string{"filefield", "Delete bucket", ">Delete<"} {
		if strings.Contains(body, bad) {
			t.Errorf("read-only page contains %q", bad)
		}
	}
}

func TestDownloadHeaders(t *testing.T) {
	file := service.GridFSFile{Name: "ä.txt", ContentType: "text/html", Length: 5}
	c := newClient(t, fakeBackend{file: file, fileBody: "hello"}, web.Options{})
	response, body := c.get("/c/dev/gridfs/app/fs/1")
	expectStatus(t, response, http.StatusOK)
	if body != "hello" {
		t.Errorf("body = %q", body)
	}
	if got := response.Header.Get("Content-Type"); got != "text/html" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := response.Header.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") || !strings.Contains(got, "filename*=UTF-8''%C3%A4.txt") {
		t.Errorf("Content-Disposition = %q", got)
	}
	if response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff")
	}
}

func TestDownloadWithoutContentTypeIsOctetStream(t *testing.T) {
	c := newClient(t, fakeBackend{file: service.GridFSFile{Name: "x"}, fileBody: ""}, web.Options{})
	response, _ := c.get("/c/dev/gridfs/app/fs/1")
	if got := response.Header.Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("Content-Type = %q", got)
	}
}

func TestDownloadMissingFileRedirectsToBucket(t *testing.T) {
	c := newClient(t, fakeBackend{err: fmt.Errorf("%w: 1", service.ErrFileNotFound)}, web.Options{})
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, _ := c.get("/c/dev/gridfs/app/fs/1")
	expectStatus(t, response, http.StatusFound)
	if got := response.Header.Get("Location"); got != "/c/dev/gridfs/app/fs" {
		t.Errorf("Location = %q", got)
	}
}

func TestUploadKeepsNameAndContentType(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
	response, _ := uploadFile(t, c, "/c/dev/gridfs/app/fs", "note.txt", "text/plain", "hi", hxHeaders(t, c))
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("HX-Redirect"); got != "/c/dev/gridfs/app/fs" {
		t.Errorf("HX-Redirect = %q", got)
	}
	if len(writes) != 1 || writes[0] != "upload:fs:note.txt:text/plain:hi" {
		t.Errorf("writes = %q", writes)
	}
}

func TestUploadWithoutFileIsRejected(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
	response, _ := c.do(http.MethodPost, "/c/dev/gridfs/app/fs", hxHeaders(t, c), url.Values{})
	expectStatus(t, response, http.StatusBadRequest)
	if len(writes) != 0 {
		t.Errorf("writes = %q", writes)
	}
}

func TestBucketWrites(t *testing.T) {
	tests := []struct {
		name, method, path string
		form               url.Values
		wantWrite          string
		wantRedirect       string
	}{
		{"create", http.MethodPost, "/c/dev/gridfs/app", url.Values{"bucket": {"photos"}}, "createbucket:photos", "/c/dev/gridfs/app/photos"},
		{"drop", http.MethodDelete, "/c/dev/gridfs/app/fs", nil, "dropbucket:fs", "/c/dev/db/app"},
		{"delete file", http.MethodDelete, "/c/dev/gridfs/app/fs/7", nil, "deletefile:fs:7", "/c/dev/gridfs/app/fs"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var writes []string
			c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
			response, _ := c.do(test.method, test.path, hxHeaders(t, c), test.form)
			expectStatus(t, response, http.StatusOK)
			if got := response.Header.Get("HX-Redirect"); got != test.wantRedirect {
				t.Errorf("HX-Redirect = %q, want %q", got, test.wantRedirect)
			}
			if len(writes) != 1 || writes[0] != test.wantWrite {
				t.Errorf("writes = %v, want [%s]", writes, test.wantWrite)
			}
		})
	}
}

func TestBucketWritesRespectModes(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{ReadOnly: true})
	response, _ := uploadFile(t, c, "/c/dev/gridfs/app/fs", "a", "text/plain", "x", hxHeaders(t, c))
	expectStatus(t, response, http.StatusOK)
	c = newClient(t, fakeBackend{writes: &writes}, web.Options{NoDelete: true})
	c.do(http.MethodDelete, "/c/dev/gridfs/app/fs/7", hxHeaders(t, c), nil)
	if len(writes) != 0 {
		t.Errorf("writes = %q", writes)
	}
}
