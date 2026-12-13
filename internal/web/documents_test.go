package web_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

var headerToken = regexp.MustCompile(`&quot;X-CSRF-Token&quot;:&quot;([^&]+)&quot;`)

// hxHeaders returns htmx-style headers carrying the session's CSRF token.
func hxHeaders(t *testing.T, c *client) http.Header {
	t.Helper()
	_, page := c.get("/")
	match := headerToken.FindStringSubmatch(page)
	if match == nil {
		t.Fatalf("no CSRF token in %s", page)
	}
	return http.Header{"X-Csrf-Token": {match[1]}, "Hx-Request": {"true"}}
}

func storedDoc(t *testing.T) bson.Raw {
	t.Helper()
	return rawDoc(t, bson.D{{Key: "_id", Value: int64(5)}, {Key: "n", Value: int32(1)}, {Key: "d", Value: float64(1)}})
}

func TestDocumentPageShowsEditableShellText(t *testing.T) {
	backend := fakeBackend{document: func(string) (bson.Raw, error) { return storedDoc(t), nil }}
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/dev/db/app/things/%7B%22$numberLong%22:%225%22%7D?skip=10&sort%5Bn%5D=-1")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{
		"Editing Document: 5", "NumberLong(5)", "d: 1.0", `name="format" type="hidden" value="shell"`,
		`hx-put="/c/dev/db/app/things/%7B%22$numberLong%22:%225%22%7D?skip=10&amp;sort%5Bn%5D=-1"`, `hx-delete=`, `hx-confirm=`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}

func TestDocumentPageReadOnlyHasNoControls(t *testing.T) {
	backend := fakeBackend{document: func(string) (bson.Raw, error) { return storedDoc(t), nil }}
	c := newClient(t, backend, web.Options{ReadOnly: true})
	_, body := c.get("/c/dev/db/app/things/5")
	if !strings.Contains(body, "Viewing Document") || strings.Contains(body, "hx-put") || strings.Contains(body, "hx-delete") || !strings.Contains(body, "readonly") {
		t.Fatalf("body = %s", body)
	}
}

func TestDocumentNotFoundRedirectsToTheCollection(t *testing.T) {
	c := newClient(t, fakeBackend{err: service.ErrDocumentNotFound}, web.Options{})
	response, _ := c.get("/c/dev/db/app/things/5")
	expectStatus(t, response, http.StatusFound)
	if got := response.Header.Get("Location"); got != "/c/dev/db/app/things" {
		t.Fatalf("Location = %q", got)
	}
}

func TestSaveAndDeleteReturnToTheSameView(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
	headers := hxHeaders(t, c)

	response, _ := c.do(http.MethodPut, "/c/dev/db/app/things/5?skip=10&sort%5Bn%5D=-1", headers, url.Values{"document": {"{a: 1}"}, "format": {"shell"}})
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("HX-Redirect"); got != "/c/dev/db/app/things?skip=10&sort%5Bn%5D=-1" {
		t.Fatalf("HX-Redirect = %q", got)
	}
	response, _ = c.do(http.MethodDelete, "/c/dev/db/app/things/5?skip=10", headers, nil)
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("HX-Redirect"); got != "/c/dev/db/app/things?skip=10" {
		t.Fatalf("HX-Redirect = %q", got)
	}
	if want := []string{"update:5:shell:{a: 1}", "delete:5"}; strings.Join(writes, "|") != strings.Join(want, "|") {
		t.Fatalf("writes = %v, want %v", writes, want)
	}
	// The success message is shown once on the next page.
	_, body := c.get("/c/dev/db/app/things")
	if !strings.Contains(body, "Document deleted!") {
		t.Fatalf("no flash in %s", body)
	}
	if _, body = c.get("/c/dev/db/app/things"); strings.Contains(body, "Document deleted!") {
		t.Fatal("flash shown twice")
	}
}

func TestWriteRequiresCSRFToken(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
	c.get("/")
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		path := "/c/dev/db/app/things"
		if method != http.MethodPost {
			path += "/5"
		}
		response, _ := c.do(method, path, nil, url.Values{"document": {"{}"}})
		expectStatus(t, response, http.StatusForbidden)
	}
	if len(writes) != 0 {
		t.Fatalf("writes without a token: %v", writes)
	}
}

func TestBadDocumentIsShownAsFragmentError(t *testing.T) {
	backend := fakeBackend{err: service.ErrBadDocument}
	c := newClient(t, backend, web.Options{})
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPut, "/c/dev/db/app/things/5", headers, url.Values{"document": {"{"}})
	expectStatus(t, response, http.StatusBadRequest)
	if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "invalid document") {
		t.Fatalf("body = %q", body)
	}
	if response.Header.Get("HX-Redirect") != "" {
		t.Fatal("error response redirected")
	}
}

func TestPlainFormPostWorksWithoutJavaScript(t *testing.T) {
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
	headers := hxHeaders(t, c)
	delete(headers, "Hx-Request")
	response, _ := c.do(http.MethodPost, "/c/dev/db/app/things", headers, url.Values{"document": {"{a: 1}"}})
	expectStatus(t, response, http.StatusFound)
	if got := response.Header.Get("Location"); got != "/c/dev/db/app/things" {
		t.Fatalf("Location = %q", got)
	}
}

func TestReadOnlyAndNoDeleteAreEnforcedOnEveryWriteRoute(t *testing.T) {
	type call struct{ method, path string }
	writeRoutes := []call{{http.MethodPost, "/c/dev/db/app/things"}, {http.MethodPut, "/c/dev/db/app/things/5"}, {http.MethodDelete, "/c/dev/db/app/things/5"}}
	tests := []struct {
		name     string
		opts     web.Options
		blocked  map[string]bool
		wantNote string
	}{
		{"open", web.Options{}, map[string]bool{}, ""},
		{"read-only", web.Options{ReadOnly: true}, map[string]bool{"POST": true, "PUT": true, "DELETE": true}, "read-only mode"},
		{"no-delete", web.Options{NoDelete: true}, map[string]bool{"DELETE": true}, "Delete operations are not permitted"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var writes []string
			c := newClient(t, fakeBackend{writes: &writes, document: func(string) (bson.Raw, error) { return storedDoc(t), nil }}, test.opts)
			headers := hxHeaders(t, c)
			for _, route := range writeRoutes {
				before := len(writes)
				response, _ := c.do(route.method, route.path, headers, url.Values{"document": {"{a: 1}"}})
				expectStatus(t, response, http.StatusOK)
				wrote := len(writes) > before
				if test.blocked[route.method] == wrote {
					t.Errorf("%s %s: blocked=%v but wrote=%v", route.method, route.path, test.blocked[route.method], wrote)
				}
				if test.blocked[route.method] && response.Header.Get("HX-Redirect") != "/" {
					t.Errorf("%s %s: HX-Redirect = %q, want /", route.method, route.path, response.Header.Get("HX-Redirect"))
				}
			}
			if test.wantNote != "" {
				if _, body := c.get("/"); !strings.Contains(body, test.wantNote) {
					t.Errorf("no %q message in %s", test.wantNote, body)
				}
			}
		})
	}
	// Reads stay available in read-only mode.
	c := newClient(t, fakeBackend{databases: []string{"app"}}, web.Options{ReadOnly: true})
	if response, _ := c.get("/c/dev/"); response.StatusCode != http.StatusOK {
		t.Fatalf("read in read-only mode = %d", response.StatusCode)
	}
}

func TestStorageErrorsDoNotLeakAsSuccess(t *testing.T) {
	c := newClient(t, fakeBackend{err: errors.New("boom")}, web.Options{})
	headers := hxHeaders(t, c)
	response, _ := c.do(http.MethodDelete, "/c/dev/db/app/things/5", headers, nil)
	expectStatus(t, response, http.StatusBadGateway)
}

// TestFormsCarryTheCSRFTokenForNonJavaScriptPosts submits the add-document form
// the way a browser without JavaScript would: urlencoded, token as a field only.
func TestFormsCarryTheCSRFTokenForNonJavaScriptPosts(t *testing.T) {
	var writes []string
	backend := fakeBackend{writes: &writes, databases: []string{"app"}, collections: []string{"things"},
		documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
			return service.DocumentsResult{Limit: 10}, nil
		}}
	c := newClient(t, backend, web.Options{})
	for _, path := range []string{"/c/dev/", "/c/dev/db/app", "/c/dev/db/app/things"} {
		_, page := c.get(path)
		if forms, tokens := strings.Count(page, `method="post"`), strings.Count(page, `name="_csrf"`); forms == 0 || forms != tokens {
			t.Errorf("%s: %d post forms but %d csrf fields", path, forms, tokens)
		}
	}
	_, page := c.get("/c/dev/db/app/things")
	token := regexp.MustCompile(`name="_csrf"[^>]*value="([^"]+)"|value="([^"]+)"[^>]*name="_csrf"`).FindStringSubmatch(page)
	value := token[1] + token[2]
	response, _ := c.do(http.MethodPost, "/c/dev/db/app/things", nil, url.Values{"document": {"{a: 1}"}, "_csrf": {value}})
	expectStatus(t, response, http.StatusFound)
	if len(writes) != 1 {
		t.Fatalf("writes = %v", writes)
	}
	response, _ = c.do(http.MethodPost, "/c/dev/db/app/things", nil, url.Values{"document": {"{a: 1}"}})
	expectStatus(t, response, http.StatusForbidden)
}

func TestSavingSendsTheRevisionAndAConflictIsShown(t *testing.T) {
	raw, err := bson.Marshal(bson.D{{Key: "_id", Value: int32(1)}, {Key: "a", Value: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	document := bson.Raw(raw)
	var writes, revisions []string
	backend := fakeBackend{writes: &writes, revisions: &revisions, document: func(string) (bson.Raw, error) { return document, nil }}
	c := newClient(t, backend, web.Options{})
	_, page := c.get("/c/dev/db/app/things/1")
	want := service.Revision(document)
	if !strings.Contains(page, `name="revision"`) || !strings.Contains(page, `value="`+want+`"`) {
		t.Fatalf("revision field missing in %s", page)
	}
	response, _ := c.do(http.MethodPut, "/c/dev/db/app/things/1", hxHeaders(t, c), url.Values{"document": {"{a: 1}"}, "format": {"shell"}, "revision": {want}})
	expectStatus(t, response, http.StatusOK)
	if len(revisions) != 1 || revisions[0] != want {
		t.Errorf("revisions = %v, want [%s]", revisions, want)
	}

	conflict := newClient(t, fakeBackend{err: fmt.Errorf("%w", service.ErrConflict)}, web.Options{})
	response, body := conflict.do(http.MethodPut, "/c/dev/db/app/things/1", hxHeaders(t, conflict), url.Values{"document": {"{a: 1}"}, "revision": {"old"}})
	expectStatus(t, response, http.StatusConflict)
	if !strings.Contains(body, "changed by someone else") || !strings.Contains(body, "your text is still") {
		t.Errorf("body = %s", body)
	}
}
