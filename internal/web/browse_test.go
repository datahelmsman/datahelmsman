package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func rawDoc(t *testing.T, document bson.D) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDatabasesAndCollectionsAreListedAsLinks(t *testing.T) {
	c := newClient(t, fakeBackend{databases: []string{"app", "x y"}, collections: []string{"things"}}, web.Options{})

	response, body := c.get("/c/dev/")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{`href="/c/dev/db/app"`, `href="/c/dev/db/x%20y"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	response, body = c.get("/c/dev/db/app")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, `href="/c/dev/db/app/things"`) || !strings.Contains(body, "Viewing Database: app") {
		t.Fatalf("collections page = %s", body)
	}
}

func TestMissingTargetsRedirectUpOneLevelOnTheConfiguredBase(t *testing.T) {
	tests := []struct {
		name, base, path string
		err              error
		want             string
	}{
		{"missing database", "", "/c/dev/db/nope", service.ErrDatabaseNotFound, "/c/dev/"},
		{"missing collection", "", "/c/dev/db/app/nope", service.ErrCollectionNotFound, "/c/dev/db/app"},
		{"configured base", "/mongo/", "/mongo/c/dev/db/nope", service.ErrDatabaseNotFound, "/mongo/c/dev/"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := newClient(t, fakeBackend{err: test.err}, web.Options{BaseURL: test.base})
			response, _ := c.get(test.path)
			expectStatus(t, response, http.StatusFound)
			if got := response.Header.Get("Location"); got != test.want {
				t.Fatalf("Location = %q, want %q", got, test.want)
			}
		})
	}
}

func TestUnknownConnectionIs404(t *testing.T) {
	c := newClient(t, fakeBackend{err: service.ErrUnknownConnection}, web.Options{})
	response, _ := c.get("/c/nope/")
	expectStatus(t, response, http.StatusNotFound)
}

func TestCollectionViewRendersRowsSortAndPaging(t *testing.T) {
	var seen service.DocumentsRequest
	backend := fakeBackend{documents: func(request service.DocumentsRequest) (service.DocumentsResult, error) {
		seen = request
		return service.DocumentsResult{
			Items: []bson.Raw{
				rawDoc(t, bson.D{{Key: "_id", Value: int32(4)}, {Key: "testItem", Value: int32(4)}}),
				rawDoc(t, bson.D{{Key: "_id", Value: int32(3)}, {Key: "testItem", Value: int32(3)}, {Key: "extra", Value: "<b>"}}),
			},
			Count: 25, Skip: request.Skip, Limit: 2,
		}, nil
	}}
	c := newClient(t, backend, web.Options{})

	response, body := c.get("/c/dev/db/app/things?view=table&sort%5BtestItem%5D=-1&skip=2&query=%7BtestItem%3A1%7D&runAggregate=on&key=k&value=v&type=n")
	expectStatus(t, response, http.StatusOK)

	if want := (service.DocumentsRequest{Key: "k", Value: "v", Type: "n", Query: "{testItem:1}", Aggregate: true, Sort: bson.D{{Key: "testItem", Value: int32(-1)}}, Skip: 2}); fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Fatalf("request = %+v, want %+v", seen, want)
	}
	for _, want := range []string{
		`<title>things · DataCraft</title>`,
		`<h1 id="pageTitle">Viewing Collection: things</h1>`,
		`id="doc-4"`, `id="doc-3"`,
		`data-column="testItem"`, `data-direction="-1"`,
		`25 documents, showing 3–4`,
		`skip=0`, `skip=4`, // previous and next
		`&lt;b&gt;`, // cell content is escaped
		`name="sort[testItem]"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "<b>") {
		t.Error("document content was not escaped")
	}
}

func TestCollectionViewFragmentForHTMX(t *testing.T) {
	backend := fakeBackend{documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
		return service.DocumentsResult{Limit: 10}, nil
	}}
	c := newClient(t, backend, web.Options{})
	response, body := c.do(http.MethodGet, "/c/dev/db/app/things", http.Header{"Hx-Request": {"true"}}, nil)
	expectStatus(t, response, http.StatusOK)
	if strings.Contains(body, "<html") || !strings.Contains(body, `id="results"`) {
		t.Fatalf("fragment = %s", body)
	}
}

func TestCollectionViewShowsBadQueryAsError(t *testing.T) {
	backend := fakeBackend{documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
		return service.DocumentsResult{}, fmt.Errorf("%w: line 1, column 4: unexpected", service.ErrBadQuery)
	}}
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/dev/db/app/things?query=%7Ba%3A")
	expectStatus(t, response, http.StatusBadRequest)
	if !strings.Contains(body, "unexpected") || !strings.Contains(body, `id="results"`) {
		t.Fatalf("body = %s", body)
	}
}

func TestCollectionDefaultsToDocumentView(t *testing.T) {
	backend := fakeBackend{documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
		return service.DocumentsResult{
			Items: []bson.Raw{rawDoc(t, bson.D{
				{Key: "_id", Value: int32(1)}, {Key: "name", Value: "<Ada>"},
				{Key: "profile", Value: bson.D{{Key: "lang", Value: "en"}, {Key: "tags", Value: bson.A{"a", "b"}}}},
			})},
			Count: 1, Limit: 20,
		}, nil
	}}
	c := newClient(t, backend, web.Options{})
	response, body := c.get("/c/dev/db/app/things")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{
		`class="mcard"`, `<span class="mkey">name</span>`, `&lt;Ada&gt;`, // escaped
		`<details class="mgroup"><summary><span class="mkey">profile</span>: <span class="mtype">Object (2 fields)</span>`,
		`Array (2)`, `view=table`, `1 documents, showing 1–1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "<th") && strings.Contains(body, `data-column=`) {
		t.Error("the document view must not render the table")
	}
	_, table := c.get("/c/dev/db/app/things?view=table")
	if !strings.Contains(table, `data-column="name"`) || strings.Contains(table, `class="mcard"`) {
		t.Error("view=table must render the table")
	}
}
