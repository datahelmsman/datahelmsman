package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestConnectionWrites(t *testing.T) {
	tests := []struct {
		name, method, path string
		form               url.Values
		want               string
	}{
		{"add", http.MethodPost, "/connections", url.Values{"name": {"prod"}, "uri": {"mongodb://h:1"}, "read_only": {"on"}, "shared": {"on"}}, "addconn:prod:mongodb://h:1:true:true"},
		{"update", http.MethodPut, "/c/prod", url.Values{"uri": {""}, "read_only": {"on"}}, "updateconn:prod::true:false"},
		{"remove", http.MethodDelete, "/c/prod", nil, "removeconn:prod"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var writes []string
			c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
			response, _ := c.do(test.method, test.path, hxHeaders(t, c), test.form)
			expectStatus(t, response, http.StatusOK)
			if got := response.Header.Get("HX-Redirect"); got != "/" {
				t.Errorf("HX-Redirect = %q", got)
			}
			if len(writes) != 1 || writes[0] != test.want {
				t.Errorf("writes = %v, want [%s]", writes, test.want)
			}
		})
	}
}

func TestConnectionErrorsAreShown(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("%w: name is required", service.ErrBadConnection),
		fmt.Errorf("%w: %q", service.ErrConnectionFixed, "default"),
		fmt.Errorf("%w: connection %q", service.ErrAlreadyExists, "x"),
	} {
		c := newClient(t, fakeBackend{err: err}, web.Options{})
		response, body := c.do(http.MethodPost, "/connections", hxHeaders(t, c), url.Values{"name": {"x"}})
		expectStatus(t, response, http.StatusBadRequest)
		if !strings.Contains(body, `role="alert"`) {
			t.Errorf("body = %q", body)
		}
	}
}

func TestConnectionListControls(t *testing.T) {
	connections := []config.Connection{
		{Name: "env", URI: "mongodb://u:secret@h:1"},
		{Name: "mine", URI: "mongodb://u:secret@h:2", ReadOnly: true},
	}
	c := newClient(t, fakeBackend{connections: connections}, web.Options{})
	_, body := c.get("/")
	for _, want := range []string{"Add connection", `href="/c/mine/edit"`, "Remove", "[read-only]", "[environment]"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "/c/env/edit") || strings.Contains(body, "secret") {
		t.Error("fixed connection editable or secret leaked")
	}

	c = newClient(t, fakeBackend{connections: connections}, web.Options{ReadOnly: true})
	_, body = c.get("/")
	for _, bad := range []string{"Add connection", "Edit", "Remove"} {
		if strings.Contains(body, bad) {
			t.Errorf("read-only list contains %q", bad)
		}
	}
}

func TestEditPageNeverShowsSecret(t *testing.T) {
	c := newClient(t, fakeBackend{connections: []config.Connection{{Name: "mine", URI: "mongodb://u:secret@h:2"}}}, web.Options{})
	response, body := c.get("/c/mine/edit")
	expectStatus(t, response, http.StatusOK)
	if strings.Contains(body, "secret") || !strings.Contains(body, `hx-put="/c/mine"`) || !strings.Contains(body, "leave empty") {
		t.Errorf("edit page = %s", body)
	}
	response, _ = c.get("/c/nope/edit")
	expectStatus(t, response, http.StatusNotFound)
}

func TestForeignConnectionChangeIsForbidden(t *testing.T) {
	c := newClient(t, fakeBackend{err: fmt.Errorf("%w", service.ErrNotAllowed)}, web.Options{})
	response, _ := c.do(http.MethodPut, "/c/abc", hxHeaders(t, c), url.Values{"uri": {"mongodb://x:1"}})
	expectStatus(t, response, http.StatusForbidden)
}

func TestSSHTunnelFieldsReachTheService(t *testing.T) {
	form := url.Values{
		"name": {"behind"}, "uri": {"postgres://h/d"}, "kind": {"postgres"},
		"ssh": {"on"}, "ssh_host": {"bastion"}, "ssh_port": {"2222"}, "ssh_user": {"deploy"}, "ssh_auth": {"password"}, "ssh_password": {"x"},
	}
	var writes []string
	c := newClient(t, fakeBackend{writes: &writes}, web.Options{})
	response, _ := c.do(http.MethodPost, "/connections", hxHeaders(t, c), form)
	expectStatus(t, response, http.StatusOK)
	if len(writes) != 2 || writes[1] != "addssh:deploy@bastion:2222:password" {
		t.Errorf("writes = %v", writes)
	}

	// Unchecked: the saved tunnel is removed, so none is passed on.
	writes = nil
	form.Del("ssh")
	response, _ = c.do(http.MethodPost, "/connections", hxHeaders(t, c), form)
	expectStatus(t, response, http.StatusOK)
	if len(writes) != 1 {
		t.Errorf("tunnel passed on although switched off: %v", writes)
	}

	writes = nil
	form.Set("ssh", "on")
	response, _ = c.do(http.MethodPut, "/c/prod", hxHeaders(t, c), form)
	expectStatus(t, response, http.StatusOK)
	if len(writes) != 2 || writes[1] != "updatessh:deploy@bastion:2222" {
		t.Errorf("update writes = %v", writes)
	}
}

func TestConnectionFormOffersTheSSHTunnel(t *testing.T) {
	c := newClient(t, fakeBackend{}, web.Options{})
	response, body := c.do(http.MethodGet, "/", nil, nil)
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{`type="password"`, `name="ssh_host"`, `name="ssh_hostkey"`, `name="ssh_password"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form lacks %s", want)
		}
	}
}
