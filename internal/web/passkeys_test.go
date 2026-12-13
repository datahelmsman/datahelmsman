package web_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/auth/authtest"
)

// postJSON sends a raw JSON body with the session's CSRF token, like the
// passkey script does.
func (c *client) postJSON(path string, body []byte, token string) (*http.Response, []byte) {
	c.t.Helper()
	request, err := http.NewRequest(http.MethodPost, c.server.URL+path, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("X-CSRF-Token", token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	data, _ := io.ReadAll(response.Body)
	return response, data
}

func (c *client) csrfToken(path string) string {
	c.t.Helper()
	_, page := c.get(path)
	return csrfFrom(c.t, page)
}

func newDevice(t *testing.T) *authtest.Authenticator {
	return authtest.New(t, passkeyRPID, passkeyOrigin)
}

func redirectOf(t *testing.T, body []byte) string {
	t.Helper()
	var reply struct {
		Redirect string `json:"redirect"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatalf("reply = %s", body)
	}
	return reply.Redirect + reply.Error
}

// addPasskeyThroughHTTP registers device for the signed-in client.
func addPasskeyThroughHTTP(t *testing.T, c *client, device *authtest.Authenticator, name string) {
	t.Helper()
	token := c.csrfToken("/account")
	response, options := c.postJSON("/account/passkeys/begin", nil, token)
	expectStatus(t, response, http.StatusOK)
	response, reply := c.postJSON("/account/passkeys/finish?name="+url.QueryEscape(name), device.Register(t, options), token)
	expectStatus(t, response, http.StatusOK)
	if got := redirectOf(t, reply); got != "/account" {
		t.Fatalf("finish reply = %s", reply)
	}
}

func TestRegisterAndSignInWithAPasskey(t *testing.T) {
	c, opts, service := signedInAdmin(t)
	device := newDevice(t)
	addPasskeyThroughHTTP(t, c, device, "laptop")

	_, account := c.get("/account")
	for _, want := range []string{"Passkey added.", "laptop", "never used", `data-passkey="register"`} {
		if !strings.Contains(account, want) {
			t.Errorf("account page lacks %q", want)
		}
	}
	user := mustAdmin(t, service)
	if len(user.Passkeys) != 1 {
		t.Fatalf("stored passkeys = %d", len(user.Passkeys))
	}

	fresh := newClient(t, fakeBackend{}, opts)
	token := fresh.csrfToken("/login")
	_, page := fresh.get("/login")
	if !strings.Contains(page, `data-passkey="login"`) {
		t.Fatal("sign-in page has no passkey button")
	}
	response, options := fresh.postJSON("/login/passkey/begin", nil, token)
	expectStatus(t, response, http.StatusOK)
	response, reply := fresh.postJSON("/login/passkey/finish", device.Assert(t, options, user.ID), token)
	expectStatus(t, response, http.StatusOK)
	if got := redirectOf(t, reply); got != "/" {
		t.Fatalf("reply = %s", reply)
	}
	response, _ = fresh.get("/")
	expectStatus(t, response, http.StatusOK)
}

func TestPasskeyCeremonyNeedsCSRFAndCannotBeReplayed(t *testing.T) {
	c, opts, service := signedInAdmin(t)
	device := newDevice(t)
	addPasskeyThroughHTTP(t, c, device, "laptop")
	user := mustAdmin(t, service)

	fresh := newClient(t, fakeBackend{}, opts)
	token := fresh.csrfToken("/login")
	response, _ := fresh.postJSON("/login/passkey/begin", nil, "")
	expectStatus(t, response, http.StatusForbidden)

	_, options := fresh.postJSON("/login/passkey/begin", nil, token)
	body := device.Assert(t, options, user.ID)
	response, _ = fresh.postJSON("/login/passkey/finish", body, token)
	expectStatus(t, response, http.StatusOK)

	// The same answer again: the ceremony state is gone, and the new session
	// has no state at all.
	again := newClient(t, fakeBackend{}, opts)
	again.csrfToken("/login")
	response, _ = again.postJSON("/login/passkey/finish", body, again.csrfToken("/login"))
	expectStatus(t, response, http.StatusBadRequest)
}

func TestWrongPasskeyDoesNotSignIn(t *testing.T) {
	c, opts, service := signedInAdmin(t)
	device := newDevice(t)
	addPasskeyThroughHTTP(t, c, device, "laptop")
	user := mustAdmin(t, service)

	fresh := newClient(t, fakeBackend{}, opts)
	token := fresh.csrfToken("/login")
	_, options := fresh.postJSON("/login/passkey/begin", nil, token)
	response, reply := fresh.postJSON("/login/passkey/finish", device.Forged(t).Assert(t, options, user.ID), token)
	expectStatus(t, response, http.StatusBadRequest)
	if strings.Contains(string(reply), "signature") || !strings.Contains(string(reply), "could not be verified") {
		t.Errorf("reply = %s", reply)
	}
	response, _ = fresh.get("/")
	expectStatus(t, response, http.StatusFound)
}

func TestRemovingAPasskey(t *testing.T) {
	c, _, service := signedInAdmin(t)
	device := newDevice(t)
	addPasskeyThroughHTTP(t, c, device, "laptop")
	response, _ := c.do(http.MethodDelete, "/account/passkeys/"+device.CredentialID(), hxHeaders(t, c), nil)
	expectStatus(t, response, http.StatusOK)
	if got := mustAdmin(t, service); len(got.Passkeys) != 0 {
		t.Error("passkey still stored")
	}
}

func TestPasskeysAreHiddenWhenNotConfigured(t *testing.T) {
	opts, _ := accounts(t)
	opts.Passkeys = false
	c := newClient(t, fakeBackend{}, opts)
	c.register(adminEmail, goodPass)
	if _, page := c.get("/account"); strings.Contains(page, "Passkeys") {
		t.Error("account page offers passkeys")
	}
	if _, page := newClient(t, fakeBackend{}, opts).get("/login"); strings.Contains(page, "data-passkey") {
		t.Error("sign-in page offers passkeys")
	}
}

func TestPasskeyButtonsCarryThePublicOrigin(t *testing.T) {
	opts, _ := accounts(t)
	opts.PublicOrigin = passkeyOrigin
	c := newClient(t, fakeBackend{}, opts)
	if _, page := c.get("/login"); !strings.Contains(page, `data-origin="`+passkeyOrigin+`"`) {
		t.Errorf("sign-in button lacks the origin: %s", page)
	}
	c.register(adminEmail, goodPass)
	if _, page := c.get("/account"); !strings.Contains(page, `data-origin="`+passkeyOrigin+`"`) {
		t.Errorf("account button lacks the origin")
	}
}
