package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestAdministrationRoutes(t *testing.T) {
	tests := []struct {
		name         string
		method, path string
		form         url.Values
		wantWrite    string
		wantRedirect string
		wantFlash    string
	}{
		{"create database", http.MethodPost, "/c/dev/", url.Values{"database": {"newdb"}, "collection": {"first"}}, "createdb:newdb:first", "/c/dev/", "Database created!"},
		{"drop database", http.MethodDelete, "/c/dev/db/app", nil, "dropdb:app", "/c/dev/", "Database deleted!"},
		{"create collection", http.MethodPost, "/c/dev/db/app", url.Values{"collection": {"things"}}, "createcoll:things", "/c/dev/db/app/things", "Collection created!"},
		{"rename collection", http.MethodPut, "/c/dev/db/app/old", url.Values{"collection": {"new"}}, "rename:old>new", "/c/dev/db/app/new", "Collection renamed!"},
		{"drop collection", http.MethodDelete, "/c/dev/db/app/things", nil, "dropcoll:things", "/c/dev/db/app", `Collection "things" deleted!`},
		{"delete matching", http.MethodPost, "/c/dev/db/app/things/delete-matching", url.Values{"query": {"{a: 1}"}}, "deletematching:{a: 1}", "/c/dev/db/app/things", `2 documents deleted from "things"`},
		{"create index", http.MethodPost, "/c/dev/db/app/things/indexes", url.Values{"index": {"{a: 1}"}}, "createindex:{a: 1}", "/c/dev/db/app/things", "Index created!"},
		{"drop index", http.MethodDelete, "/c/dev/db/app/things/indexes/a_1", nil, "dropindex:a_1", "/c/dev/db/app/things", "Index deleted!"},
		{"start copy", http.MethodPost, "/c/dev/copy", url.Values{"sourceDB": {"app"}, "collection": {"things"}, "destConn": {"other"}, "destDB": {"copy"}, "overwrite": {"on"}},
			"copy:{SourceConn:dev SourceDB:app Collection:things DestConn:other DestDB:copy Overwrite:true}", "/tasks", "Copy started."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var writes []string
			c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
			headers := hxHeaders(t, c)
			response, _ := c.do(test.method, test.path, headers, test.form)
			expectStatus(t, response, http.StatusOK)
			if got := response.Header.Get("HX-Redirect"); got != test.wantRedirect {
				t.Fatalf("HX-Redirect = %q, want %q", got, test.wantRedirect)
			}
			if len(writes) != 1 || writes[0] != test.wantWrite {
				t.Fatalf("writes = %v, want [%s]", writes, test.wantWrite)
			}
			if _, page := c.get("/"); !strings.Contains(page, test.wantFlash) {
				t.Fatalf("flash %q missing in %s", test.wantFlash, page)
			}
		})
	}
}

func TestAdministrationErrorsAreShownNotRedirected(t *testing.T) {
	tests := []struct {
		err  error
		code int
	}{
		{fmt.Errorf("%w: database %q", service.ErrBadName, "bad name"), http.StatusBadRequest},
		{fmt.Errorf("%w: collection %q", service.ErrAlreadyExists, "x"), http.StatusBadRequest},
		{fmt.Errorf("%w: choose a different database", service.ErrSameTarget), http.StatusBadRequest},
		{fmt.Errorf("%w: %q", service.ErrReadOnlyConnection, "prod"), http.StatusForbidden},
	}
	for _, test := range tests {
		c := newClient(t, fakeBackend{err: test.err}, web.Options{})
		headers := hxHeaders(t, c)
		response, body := c.do(http.MethodPost, "/c/dev/copy", headers, url.Values{"sourceDB": {"app"}, "destConn": {"dev"}, "destDB": {"app"}})
		expectStatus(t, response, test.code)
		if !strings.Contains(body, `role="alert"`) || response.Header.Get("HX-Redirect") != "" {
			t.Errorf("%v: body = %q, redirect = %q", test.err, body, response.Header.Get("HX-Redirect"))
		}
	}
}

func TestAdministrationHonoursReadOnlyAndNoDelete(t *testing.T) {
	deletes := []struct{ method, path string }{
		{http.MethodDelete, "/c/dev/db/app"}, {http.MethodDelete, "/c/dev/db/app/things"},
		{http.MethodDelete, "/c/dev/db/app/things/indexes/a_1"},
	}
	writes := []struct{ method, path string }{
		{http.MethodPost, "/c/dev/"}, {http.MethodPost, "/c/dev/db/app"}, {http.MethodPut, "/c/dev/db/app/things"},
		{http.MethodPost, "/c/dev/db/app/things/delete-matching"}, {http.MethodPost, "/c/dev/db/app/things/indexes"}, {http.MethodPost, "/c/dev/copy"},
	}
	run := func(opts web.Options, calls []struct{ method, path string }) []string {
		var recorded []string
		c := newClient(t, fakeBackend{writes: &recorded}, opts)
		headers := hxHeaders(t, c)
		for _, call := range calls {
			c.do(call.method, call.path, headers, url.Values{"database": {"x"}, "collection": {"x"}, "query": {"{a:1}"}, "index": {"{a:1}"}})
		}
		return recorded
	}
	if got := run(web.Options{ReadOnly: true}, append(deletes, writes...)); len(got) != 0 {
		t.Errorf("read-only mode wrote: %v", got)
	}
	if got := run(web.Options{NoDelete: true}, deletes); len(got) != 0 {
		t.Errorf("no-delete mode deleted: %v", got)
	}
	if got := run(web.Options{NoDelete: true}, writes); len(got) != len(writes) {
		t.Errorf("no-delete mode blocked non-delete writes: %v", got)
	}
	if got := run(web.Options{}, append(deletes, writes...)); len(got) != len(deletes)+len(writes) {
		t.Errorf("open mode recorded %d of %d writes", len(got), len(deletes)+len(writes))
	}
}

func TestManagementControlsAreHiddenWhenNotAllowed(t *testing.T) {
	backend := fakeBackend{
		databases: []string{"app"}, collections: []string{"things"},
		documents: func(service.DocumentsRequest) (service.DocumentsResult, error) {
			return service.DocumentsResult{Limit: 10}, nil
		},
		indexes: []service.IndexInfo{{Name: "_id_", Keys: `{"_id":1}`, Size: 4096}, {Name: "a_1", Keys: `{"a":1}`, Unique: true, Size: -1}},
	}
	open := newClient(t, backend, web.Options{BaseURL: "/m/", MaxPropSize: 1000})
	_, body := open.get("/m/c/dev/db/app/things")
	for _, want := range []string{"Manage collection", `hx-put="/m/c/dev/db/app/things"`, `hx-post="/m/c/dev/copy"`, `hx-delete="/m/c/dev/db/app/things"`,
		`hx-delete="/m/c/dev/db/app/things/indexes/a_1"`, "delete-matching", "unique"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "indexes/_id_") {
		t.Error("the _id index offers a drop button")
	}
	for name, opts := range map[string]web.Options{"read-only": {ReadOnly: true}, "no-delete": {NoDelete: true}} {
		c := newClient(t, backend, opts)
		_, body := c.get("/c/dev/db/app/things")
		if name == "read-only" && (strings.Contains(body, "Manage collection") || strings.Contains(body, "Add document")) {
			t.Errorf("%s: write controls shown", name)
		}
		if name == "no-delete" && (strings.Contains(body, "Drop collection") || strings.Contains(body, "delete-matching") || strings.Contains(body, "indexes/a_1")) {
			t.Errorf("%s: delete controls shown", name)
		}
	}
	_, page := open.get("/m/c/dev/db/app")
	for _, want := range []string{"Create collection", "Copy database to", "Delete database"} {
		if !strings.Contains(page, want) {
			t.Errorf("database page missing %q", want)
		}
	}
}

func TestTasksPagePollsOnlyWhileRunning(t *testing.T) {
	running := fakeBackend{taskList: []tasks.Task{{ID: 3, Description: "Copy a to b", State: tasks.Running, Copied: 5, Total: 10, Detail: "items", StartedAt: time.Now()}}}
	c := newClient(t, running, web.Options{})
	response, body := c.get("/tasks")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"Copy a to b", `hx-trigger="every 1s"`, `hx-get="/tasks/list"`, `value="5"`, `max="10"`, `hx-post="/tasks/3/cancel"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	finished := fakeBackend{taskList: []tasks.Task{{ID: 3, Description: "Copy a to b", State: tasks.Failed, Err: "boom", Total: -1}}}
	_, list := newClient(t, finished, web.Options{}).get("/tasks/list")
	if strings.Contains(list, "every 1s") || strings.Contains(list, "Cancel") || !strings.Contains(list, "boom") {
		t.Errorf("finished list = %s", list)
	}
	var writes []string
	cancel := newClient(t, fakeBackend{writes: &writes, taskList: running.taskList}, web.Options{})
	response, _ = cancel.do(http.MethodPost, "/tasks/3/cancel", hxHeaders(t, cancel), nil)
	expectStatus(t, response, http.StatusOK)
	if len(writes) != 1 || writes[0] != "cancel:3" {
		t.Fatalf("writes = %v", writes)
	}
	response, _ = cancel.do(http.MethodPost, "/tasks/x/cancel", hxHeaders(t, cancel), nil)
	expectStatus(t, response, http.StatusBadRequest)
}

func TestTasksRequireSignIn(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{Auth: config.AuthForm, Username: testUser, Password: testPass})
	response, _ := c.get("/tasks")
	expectStatus(t, response, http.StatusFound)
}
