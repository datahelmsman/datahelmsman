package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/web"
)

func desktopRequest(handler http.Handler, host, target string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, target, nil)
	request.Host = host
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestDesktopStartLinkWorksOnceAndOnlyOnLoopback(t *testing.T) {
	handler := web.New(fakeBackend{}, web.Options{Desktop: &web.Desktop{Token: "secret", UserID: "u1"}})

	if got := desktopRequest(handler, "127.0.0.1:5000", "/desktop/start?token=wrong").Code; got != http.StatusForbidden {
		t.Errorf("wrong token = %d", got)
	}
	if got := desktopRequest(handler, "evil.example:5000", "/desktop/start?token=secret").Code; got != http.StatusForbidden {
		t.Errorf("rebound host = %d", got)
	}
	first := desktopRequest(handler, "localhost:5000", "/desktop/start?token=secret")
	if first.Code != http.StatusFound || first.Header().Get("Location") != "/" {
		t.Errorf("start = %d %q", first.Code, first.Header().Get("Location"))
	}
	if got := desktopRequest(handler, "127.0.0.1:5000", "/desktop/start?token=secret").Code; got != http.StatusForbidden {
		t.Errorf("second use = %d", got)
	}
}

func TestDesktopRouteDoesNotExistInServerMode(t *testing.T) {
	handler := web.New(fakeBackend{}, web.Options{})
	if got := desktopRequest(handler, "example.org", "/desktop/start?token=x").Code; got == http.StatusFound {
		t.Errorf("server mode offers the desktop start link")
	}
}

func TestEmbeddedDesktopNeedsNoCookiesNoStartLinkAndAnyHost(t *testing.T) {
	handler := web.New(fakeBackend{}, web.Options{Desktop: &web.Desktop{UserID: "u1", Embedded: true}})
	// No cookie, a webview host name: still the signed-in local user.
	response := desktopRequest(handler, "wails.localhost", "/")
	if response.Code != http.StatusOK {
		t.Errorf("embedded home = %d, want 200", response.Code)
	}
	if got := desktopRequest(handler, "wails.localhost", "/desktop/start?token=").Code; got == http.StatusFound {
		t.Errorf("embedded mode offers a start link")
	}
}

func TestSingleUserHidesAccountAndAdminEntries(t *testing.T) {
	handler := web.New(fakeBackend{}, web.Options{Desktop: &web.Desktop{UserID: "u1", Embedded: true}})
	body := desktopRequest(handler, "wails.localhost", "/").Body.String()
	for _, hidden := range []string{"Sign out", ">Admin<", "/account"} {
		if strings.Contains(body, hidden) {
			t.Errorf("single-user page still shows %q", hidden)
		}
	}
}
