package web_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func exportDocs(t *testing.T) []bson.Raw {
	t.Helper()
	return []bson.Raw{
		rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "testItem", Value: int32(1)}, {Key: "n", Value: int64(7)}}),
		rawDoc(t, bson.D{{Key: "_id", Value: int32(2)}, {Key: "testItem", Value: int32(2)}}),
	}
}

func TestExportHeadersAndFormats(t *testing.T) {
	var requests []service.DocumentsRequest
	backend := fakeBackend{exportDocs: exportDocs(t), exported: &requests}
	c := newClient(t, backend, web.Options{})

	response, body := c.get("/c/dev/db/app/things/export")
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("Content-Disposition"); got != `attachment; filename="things.json"; filename*=UTF-8''things.json` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := response.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"_id":1`) || !strings.Contains(lines[0], `"n":7`) || strings.Contains(body, "[object Object]") {
		t.Errorf("lines body = %q", body)
	}

	_, body = c.get("/c/dev/db/app/things/export?canonical=on")
	if !strings.Contains(body, `{"$numberInt":"1"}`) || !strings.Contains(body, `{"$numberLong":"7"}`) {
		t.Errorf("canonical body = %q", body)
	}

	response, body = c.get("/c/dev/db/app/things/expArr")
	expectStatus(t, response, http.StatusOK)
	if !strings.HasPrefix(body, "[{") || !strings.HasSuffix(body, "}]") || strings.Count(body, `"_id"`) != 2 || response.Header.Get("Content-Type") != "application/json" {
		t.Errorf("array body = %q", body)
	}

	response, body = c.get("/c/dev/db/app/things/expCsv")
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("Content-Disposition"); got != `attachment; filename="things.csv"; filename*=UTF-8''things.csv` {
		t.Errorf("csv Content-Disposition = %q", got)
	}
	if response.Header.Get("Content-Type") != "text/csv" || body != "\"_id\",\"testItem\",\"n\"\n1,1,7\n2,2," {
		t.Errorf("csv = %q %q", response.Header.Get("Content-Type"), body)
	}
	if len(requests) != 4 {
		t.Fatalf("export requests = %d", len(requests))
	}
}

func TestExportUsesTheViewsSelectionWithoutPaging(t *testing.T) {
	var requests []service.DocumentsRequest
	c := newClient(t, fakeBackend{exportDocs: exportDocs(t), exported: &requests}, web.Options{})
	c.get("/c/dev/db/app/things/export?runAggregate=on&query=%5B%7B%24match%3A%7BtestItem%3A1%7D%7D%5D&sort%5BtestItem%5D=-1&skip=40&projection=%7Bn%3A1%7D")
	if len(requests) != 1 {
		t.Fatal("no export request")
	}
	got := requests[0]
	if !got.Aggregate || got.Query != "[{$match:{testItem:1}}]" || got.Projection != "{n:1}" || len(got.Sort) != 1 || got.Sort[0].Key != "testItem" {
		t.Errorf("request = %+v", got)
	}
}

func TestExportFilenameWithOddCollectionName(t *testing.T) {
	c := newClient(t, fakeBackend{exportDocs: exportDocs(t)}, web.Options{})
	response, _ := c.get("/c/dev/db/app/caf%C3%A9%22x/export")
	got := response.Header.Get("Content-Disposition")
	if !strings.Contains(got, `filename="caf__x.json"`) || !strings.Contains(got, `filename*=UTF-8''caf%C3%A9%22x.json`) {
		t.Errorf("Content-Disposition = %q", got)
	}
}

func TestExportErrors(t *testing.T) {
	bad := newClient(t, fakeBackend{err: service.ErrBadQuery}, web.Options{})
	response, _ := bad.get("/c/dev/db/app/things/expCsv?query=%7B")
	expectStatus(t, response, http.StatusBadRequest)
	missing := newClient(t, fakeBackend{err: service.ErrCollectionNotFound}, web.Options{})
	response, _ = missing.get("/c/dev/db/app/nope/export")
	expectStatus(t, response, http.StatusFound)
	if got := response.Header.Get("Location"); got != "/c/dev/db/app" {
		t.Errorf("Location = %q", got)
	}
}

func TestStreamedExportThatFailsMidwayIsCutOff(t *testing.T) {
	docs := exportDocs(t)
	c := newClient(t, fakeBackend{exportDocs: docs, exportFailAt: 1}, web.Options{})
	response, err := c.http.Get(c.server.URL + "/c/dev/db/app/things/export")
	if err != nil {
		return // the connection was aborted before headers arrived: also a failure signal
	}
	defer func() { _ = response.Body.Close() }()
	if _, err := io.ReadAll(response.Body); err == nil {
		t.Fatal("a truncated export looked like a complete download")
	}
}

func TestExportsStayAvailableInReadOnlyMode(t *testing.T) {
	c := newClient(t, fakeBackend{exportDocs: exportDocs(t)}, web.Options{ReadOnly: true})
	response, _ := c.get("/c/dev/db/app/things/expCsv")
	expectStatus(t, response, http.StatusOK)
}

func TestCollectionViewLinksToExportsWithTheCurrentSelection(t *testing.T) {
	backend := fakeBackend{documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
		return service.DocumentsResult{Limit: 10}, nil
	}}
	c := newClient(t, backend, web.Options{})
	_, body := c.get("/c/dev/db/app/things?key=a&value=b&skip=20")
	for _, want := range []string{`href="/c/dev/db/app/things/export?key=a&amp;value=b"`, `/expArr?`, `/expCsv?`, "canonical=on", "download"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "export?key=a&amp;skip") || strings.Contains(body, "skip=20\" download") {
		t.Error("export links carry the page offset")
	}
}

func upload(t *testing.T, c *client, path, filename, content string, headers http.Header) (*http.Response, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("import-file", filename)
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

func TestImportUploadsAFile(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes, imported: 2}, web.Options{})
	headers := hxHeaders(t, c)
	response, _ := upload(t, c, "/c/dev/db/app/things/import?skip=10", "dump.json", "{\"a\":1}\n{\"a\":2}\n", headers)
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("HX-Redirect"); got != "/c/dev/db/app/things?skip=10" {
		t.Errorf("HX-Redirect = %q", got)
	}
	if len(writes) != 1 || writes[0] != "import:{\"a\":1}\n{\"a\":2}\n" {
		t.Errorf("writes = %q", writes)
	}
	if _, page := c.get("/"); !strings.Contains(page, "2 documents inserted") {
		t.Errorf("no flash in %s", page)
	}
}

func TestImportWithoutJavaScriptUsesTheFormToken(t *testing.T) {
	var writes []string
	backend := fakeBackend{writes: &writes, imported: 1, collections: []string{"things"}, documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
		return service.DocumentsResult{Limit: 10}, nil
	}}
	c := newClient(t, backend, web.Options{})
	_, page := c.get("/c/dev/db/app/things")
	if !strings.Contains(page, `enctype="multipart/form-data"`) || !strings.Contains(page, `name="import-file"`) {
		t.Fatalf("no import form in %s", page)
	}
	response, _ := upload(t, c, "/c/dev/db/app/things/import", "x.json", "{}", nil)
	expectStatus(t, response, http.StatusForbidden)
	if len(writes) != 0 {
		t.Fatalf("imported without a token: %v", writes)
	}
}

func TestImportRejections(t *testing.T) {
	tests := []struct {
		name, file, content string
		opts                web.Options
		code                int
		message             string
	}{
		{"csv is refused", "data.csv", "a,b\n1,2", web.Options{}, http.StatusBadRequest, "CSV cannot be imported"},
		{"too large", "big.json", strings.Repeat("x", 4096), web.Options{MaxBodyBytes: 1024}, http.StatusRequestEntityTooLarge, "too large"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var writes []string
			c := newClient(t, fakeBackend{writes: &writes}, test.opts)
			response, body := upload(t, c, "/c/dev/db/app/things/import", test.file, test.content, hxHeaders(t, c))
			expectStatus(t, response, test.code)
			if !strings.Contains(body, test.message) || len(writes) != 0 {
				t.Errorf("body = %q, writes = %v", body, writes)
			}
		})
	}
	// A request without a file.
	c := newClient(t, fakeBackend{}, web.Options{})
	response, body := c.do(http.MethodPost, "/c/dev/db/app/things/import", hxHeaders(t, c), nil)
	expectStatus(t, response, http.StatusBadRequest)
	if !strings.Contains(body, "Choose a file") {
		t.Errorf("body = %q", body)
	}
}

func TestImportIsBlockedInReadOnlyMode(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{ReadOnly: true})
	response, _ := upload(t, c, "/c/dev/db/app/things/import", "a.json", "{}", hxHeaders(t, c))
	expectStatus(t, response, http.StatusOK)
	if len(writes) != 0 || response.Header.Get("HX-Redirect") != "/" {
		t.Errorf("writes = %v, redirect = %q", writes, response.Header.Get("HX-Redirect"))
	}
}
