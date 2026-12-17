package web_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/kv"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func kvBackend(writes *[]string, mutate func(*fakeBackend)) fakeBackend {
	backend := fakeBackend{
		writes: writes,
		connections: []config.Connection{
			{ID: "cache", Name: "cache", Kind: config.KindRedis, URI: "redis://x:6379"},
			{ID: "ro", Name: "ro", Kind: config.KindRedis, URI: "redis://x:6379", ReadOnly: true},
		},
		kvKeys:  []kv.KeyInfo{{Name: "user:1", Type: "hash", TTL: time.Minute}, {Name: "a<b>", Type: "string"}},
		kvNodes: []kv.Node{{Name: "user", Prefix: "user:", Count: 2}, {Name: "cfg", Key: "cfg"}},
		kvValue: kv.Value{Name: "k", Type: "string", String: "<script>", Size: 8, TTL: 30 * time.Second},
		kvOut:   "\"v\"",
	}
	if mutate != nil {
		mutate(&backend)
	}
	return backend
}

func TestKeyListShowsKeysNotTablesOrDocuments(t *testing.T) {
	c := newClient(t, kvBackend(nil, nil), web.Options{})
	response, body := c.get("/c/cache/")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"user:1", "a&lt;b&gt;", "hash", "1m0s", "7.2.0", "/c/cache/key?name=user%3A1", "New string key", `data-panel-url="/c/cache/kvconsole"`} {
		if !strings.Contains(body, want) {
			t.Errorf("key list lacks %q", want)
		}
	}
	for _, forbidden := range []string{"sql-nav", "Databases", "<b>"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("key list contains %q", forbidden)
		}
	}
}

func TestKeyViewEscapesValuesAndOffersEditing(t *testing.T) {
	c := newClient(t, kvBackend(nil, nil), web.Options{})
	_, body := c.get("/c/cache/key?name=k")
	if !strings.Contains(body, "&lt;script&gt;") || strings.Contains(body, "<script>") {
		t.Errorf("value not escaped: %s", body)
	}
	for _, want := range []string{"Set expiry", "Delete key", `hx-put="/c/cache/key?name=k"`} {
		if !strings.Contains(body, want) {
			t.Errorf("key view lacks %q", want)
		}
	}
	_, body = c.get("/c/ro/key?name=k")
	for _, forbidden := range []string{"Set expiry", "Delete key", "hx-put"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("read-only key view offers %q", forbidden)
		}
	}
}

func TestKeyTreeFoldsAtColons(t *testing.T) {
	c := newClient(t, kvBackend(nil, nil), web.Options{})
	response, body := c.get("/c/cache/tree")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{"user (2)", "cfg", "kvtree?prefix=user%3A", "pattern=user%3A%2A"} {
		if !strings.Contains(body, want) {
			t.Errorf("tree lacks %q:\n%s", want, body)
		}
	}
}

func TestKeyWritesAndPolicy(t *testing.T) {
	var writes []string
	c := newClient(t, kvBackend(&writes, nil), web.Options{})
	headers := hxHeaders(t, c)
	for _, step := range []struct {
		method, path string
		form         url.Values
	}{
		{http.MethodPost, "/c/cache/key", url.Values{"name": {"n"}, "value": {"v"}, "ttl": {"60"}}},
		{http.MethodPut, "/c/cache/key?name=n", url.Values{"value": {"w"}}},
		{http.MethodPost, "/c/cache/key/hash?name=h", url.Values{"field": {"f"}, "value": {"1"}}},
		{http.MethodDelete, "/c/cache/key/hash?name=h&field=f", nil},
		{http.MethodDelete, "/c/cache/key?name=n", nil},
		{http.MethodDelete, "/c/cache/keys?prefix=user%3A", nil},
	} {
		response, _ := c.do(step.method, step.path, headers, step.form)
		expectStatus(t, response, http.StatusOK)
	}
	want := []string{"kvset:cache:n:v:false", "kvttl:cache:n:1m0s", "kvset:cache:n:w:true", "kvhset:cache:h:f:1", "kvhdel:cache:h:f", "kvdel:cache:n", "kvdelprefix:cache:user:"}
	var got []string
	for _, w := range writes {
		if strings.HasPrefix(w, "kv") && !strings.HasPrefix(w, "kvscan") && !strings.HasPrefix(w, "kvinfo") && !strings.HasPrefix(w, "kvget") {
			got = append(got, w)
		}
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("writes = %v, want %v", got, want)
	}

	// A bad expiry is refused before anything is written.
	writes = nil
	response, body := c.do(http.MethodPost, "/c/cache/key", headers, url.Values{"name": {"n"}, "ttl": {"soon"}})
	expectStatus(t, response, http.StatusBadRequest)
	if !strings.Contains(body, "seconds") || len(writes) != 0 {
		t.Errorf("bad ttl: %q %v", body, writes)
	}

	// Read-only and no-delete apply.
	ro := newClient(t, kvBackend(nil, nil), web.Options{ReadOnly: true})
	response, _ = ro.do(http.MethodPost, "/c/cache/key", hxHeaders(t, ro), url.Values{"name": {"n"}})
	if response.StatusCode == http.StatusOK && strings.Contains(response.Header.Get("Hx-Redirect"), "key?name=n") {
		t.Error("write accepted in read-only mode")
	}
}

func TestKeyConsoleShowsAnswersAndRefusals(t *testing.T) {
	var writes []string
	c := newClient(t, kvBackend(&writes, nil), web.Options{NoDelete: true})
	headers := hxHeaders(t, c)
	response, body := c.do(http.MethodPost, "/c/cache/kvconsole", headers, url.Values{"command": {"GET k"}})
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "&gt; GET k") || !strings.Contains(body, "&#34;v&#34;") && !strings.Contains(body, `"v"`) {
		t.Errorf("answer = %s", body)
	}
	found := false
	for _, w := range writes {
		found = found || w == "kvexec:cache:GET k:true"
	}
	if !found {
		t.Errorf("console did not pass the no-delete policy on: %v", writes)
	}
	// The panel form itself.
	_, body = c.get("/c/cache/kvconsole")
	if !strings.Contains(body, `name="command"`) {
		t.Errorf("panel = %s", body)
	}
}

// The global read-only mode reaches the consoles of every kind of connection.
func TestGlobalReadOnlyReachesTheConsoles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend func(*[]string) fakeBackend
		path    string
		form    url.Values
		want    string
	}{
		{"kv", func(w *[]string) fakeBackend { return kvBackend(w, nil) }, "/c/cache/kvconsole", url.Values{"command": {"SET a b"}}, "kvexec:cache:SET a b:false:ro"},
		{"cql", cqlBackend, "/c/wide/cqlconsole", url.Values{"statement": {"DROP TABLE a.b"}}, "cqlexec:wide:DROP TABLE a.b:false:ro"},
		{"couchbase", cbBackend, "/c/cbc/cbconsole", url.Values{"statement": {"DELETE FROM a"}}, "cbexec:cbc:DELETE FROM a:false:ro"},
	} {
		var writes []string
		c := newClient(t, tc.backend(&writes), web.Options{ReadOnly: true})
		c.do(http.MethodPost, tc.path, hxHeaders(t, c), tc.form)
		if !slices.Contains(writes, tc.want) {
			t.Errorf("%s: console was not told about read-only mode: %v", tc.name, writes)
		}
	}
}
