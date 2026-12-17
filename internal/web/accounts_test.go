package web_test

import (
	"bytes"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

const (
	passkeyRPID   = "localhost"
	passkeyOrigin = "http://localhost:8081"
	adminEmail    = "admin@example.org"
	userEmail     = "user@example.org"
	goodPass      = "correct horse battery"
)

// accounts returns web options backed by a real auth service on a temporary
// database; the hashing is cheap so the tests stay fast.
func accounts(t *testing.T) (web.Options, *auth.Service) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := secret.NewBox(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	service, err := auth.New(db, auth.Options{Params: auth.Params{Memory: 8, Time: 1, Threads: 1}, AllowRegistration: true, Box: box,
		WebAuthn: &auth.WebAuthnConfig{RPID: passkeyRPID, Name: "test", Origins: []string{passkeyOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	return web.Options{Accounts: service, AllowRegistration: true, TwoFactor: true, Passkeys: true}, service
}

func (c *client) signInAs(email, password string) *http.Response {
	c.t.Helper()
	_, page := c.get("/login")
	response, _ := c.do(http.MethodPost, "/login", nil, url.Values{"email": {email}, "password": {password}, "_csrf": {csrfFrom(c.t, page)}})
	return response
}

func (c *client) register(email, password string) *http.Response {
	c.t.Helper()
	_, page := c.get("/register")
	response, _ := c.do(http.MethodPost, "/register", nil, url.Values{"email": {email}, "password": {password}, "_csrf": {csrfFrom(c.t, page)}})
	return response
}

// signedInAdmin registers the first account (the admin) and signs in.
func signedInAdmin(t *testing.T) (*client, web.Options, *auth.Service) {
	t.Helper()
	opts, service := accounts(t)
	c := newClient(t, fakeBackend{}, opts)
	expectStatus(t, c.register(adminEmail, goodPass), http.StatusFound) // registering the first admin signs in
	return c, opts, service
}

func location(t *testing.T, response *http.Response) string {
	t.Helper()
	return response.Header.Get("Location")
}

func TestAnonymousVisitorsAreSentToSignIn(t *testing.T) {
	opts, _ := accounts(t)
	c := newClient(t, fakeBackend{}, opts)
	for _, path := range []string{"/", "/c/dev/", "/c/dev/db/app", "/c/dev/db/app/things", "/tasks", "/account", "/admin/users", "/c/dev/gridfs/app/fs"} {
		response, _ := c.get(path)
		expectStatus(t, response, http.StatusFound)
		if got := location(t, response); got != "/login" {
			t.Errorf("%s: Location = %q", path, got)
		}
	}
}

func TestHealthStaysOpen(t *testing.T) {
	opts, _ := accounts(t)
	response, _ := newClient(t, fakeBackend{}, opts).get("/status")
	expectStatus(t, response, http.StatusOK)
}

func TestSignInPageHasPasswordManagerHints(t *testing.T) {
	opts, _ := accounts(t)
	_, body := newClient(t, fakeBackend{}, opts).get("/login")
	for _, want := range []string{`name="email"`, `autocomplete="username"`, `autocomplete="current-password"`, "Create an account"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestFirstRegistrationBecomesSignedInAdmin(t *testing.T) {
	c, _, _ := signedInAdmin(t)
	response, body := c.get("/")
	expectStatus(t, response, http.StatusOK)
	for _, want := range []string{adminEmail, "Users", "Sign out", "you are the admin"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}

func TestSecondUserWaitsForApproval(t *testing.T) {
	opts, service := accounts(t)
	admin := newClient(t, fakeBackend{}, opts)
	admin.register(adminEmail, goodPass)

	user := newClient(t, fakeBackend{}, opts)
	expectStatus(t, user.register(userEmail, goodPass), http.StatusFound)
	response, _ := user.get("/")
	expectStatus(t, response, http.StatusFound) // not signed in
	_, page := user.get("/login")
	if !strings.Contains(page, "waiting for approval") && !strings.Contains(page, "Account created") {
		t.Errorf("no hint in %s", page)
	}

	response = user.signInAs(userEmail, goodPass)
	if got := location(t, response); got != "/login" {
		t.Errorf("pending sign-in Location = %q", got)
	}
	if _, body := user.get("/login"); !strings.Contains(body, "waiting for approval") {
		t.Errorf("pending message missing: %s", body)
	}

	// The admin approves through the UI.
	_, users := admin.get("/admin/users")
	if !strings.Contains(users, userEmail) || !strings.Contains(users, "Approve") {
		t.Fatalf("users page = %s", users)
	}
	pending, _ := service.Users(mustAdmin(t, service))
	var id string
	for _, u := range pending {
		if u.Email == userEmail {
			id = u.ID
		}
	}
	response, _ = admin.do(http.MethodPost, "/admin/users/"+id+"/approve", hxHeaders(t, admin), nil)
	expectStatus(t, response, http.StatusOK)

	expectStatus(t, user.signInAs(userEmail, goodPass), http.StatusFound)
	response, _ = user.get("/")
	expectStatus(t, response, http.StatusOK)
}

func mustAdmin(t *testing.T, service *auth.Service) store.User {
	t.Helper()
	user, err := service.Authenticate(adminEmail, goodPass)
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func TestNormalUserCannotReachAdminPages(t *testing.T) {
	opts, service := accounts(t)
	admin := newClient(t, fakeBackend{}, opts)
	admin.register(adminEmail, goodPass)
	user := newClient(t, fakeBackend{}, opts)
	user.register(userEmail, goodPass)
	for _, u := range mustUsers(t, service) {
		if u.Email == userEmail {
			_ = service.Approve(mustAdmin(t, service), u.ID)
		}
	}
	user.signInAs(userEmail, goodPass)

	response, _ := user.get("/admin/users")
	expectStatus(t, response, http.StatusForbidden)
	response, _ = user.do(http.MethodPost, "/admin/users/x/approve", hxHeaders(t, user), nil)
	expectStatus(t, response, http.StatusForbidden)
	response, _ = user.do(http.MethodDelete, "/admin/users/x", hxHeaders(t, user), nil)
	expectStatus(t, response, http.StatusForbidden)
	_, body := user.get("/")
	if strings.Contains(body, "admin/users") {
		t.Error("navigation shows the admin link to a normal user")
	}
}

func mustUsers(t *testing.T, service *auth.Service) []store.User {
	t.Helper()
	users, err := service.Users(mustAdmin(t, service))
	if err != nil {
		t.Fatal(err)
	}
	return users
}

func TestDisablingAUserEndsTheirSessionAtOnce(t *testing.T) {
	opts, service := accounts(t)
	admin := newClient(t, fakeBackend{}, opts)
	admin.register(adminEmail, goodPass)
	user := newClient(t, fakeBackend{}, opts)
	user.register(userEmail, goodPass)
	var id string
	for _, u := range mustUsers(t, service) {
		if u.Email == userEmail {
			id = u.ID
		}
	}
	_ = service.Approve(mustAdmin(t, service), id)
	user.signInAs(userEmail, goodPass)
	response, _ := user.get("/")
	expectStatus(t, response, http.StatusOK)

	response, _ = admin.do(http.MethodPost, "/admin/users/"+id+"/disable", hxHeaders(t, admin), nil)
	expectStatus(t, response, http.StatusOK)
	response, _ = user.get("/")
	expectStatus(t, response, http.StatusFound)
}

func TestLastAdminCannotBeRemovedThroughTheUI(t *testing.T) {
	c, _, service := signedInAdmin(t)
	id := mustUsers(t, service)[0].ID
	for _, action := range []string{"disable", "make-user"} {
		response, _ := c.do(http.MethodPost, "/admin/users/"+id+"/"+action, hxHeaders(t, c), nil)
		expectStatus(t, response, http.StatusConflict)
	}
	response, _ := c.do(http.MethodDelete, "/admin/users/"+id, hxHeaders(t, c), nil)
	expectStatus(t, response, http.StatusConflict)
}

func TestResetPasswordForcesAChange(t *testing.T) {
	opts, service := accounts(t)
	admin := newClient(t, fakeBackend{}, opts)
	admin.register(adminEmail, goodPass)
	user := newClient(t, fakeBackend{}, opts)
	user.register(userEmail, goodPass)
	var id string
	for _, u := range mustUsers(t, service) {
		if u.Email == userEmail {
			id = u.ID
		}
	}
	_ = service.Approve(mustAdmin(t, service), id)

	response, _ := admin.do(http.MethodPost, "/admin/users/"+id+"/reset-password", hxHeaders(t, admin), nil)
	expectStatus(t, response, http.StatusOK)
	_, page := admin.get("/admin/users")
	marker := "Temporary password (shown once, the user must change it at the next sign-in): "
	start := strings.Index(page, marker)
	if start < 0 {
		t.Fatalf("temporary password not shown: %s", page)
	}
	temporary := page[start+len(marker) : start+len(marker)+16]
	if _, again := admin.get("/admin/users"); strings.Contains(again, marker) {
		t.Error("temporary password shown twice")
	}

	expectStatus(t, user.signInAs(userEmail, temporary), http.StatusFound)
	response, _ = user.get("/c/dev/")
	if got := location(t, response); got != "/account" {
		t.Fatalf("Location = %q, want /account", got)
	}
	_, form := user.get("/account")
	response, _ = user.do(http.MethodPost, "/account/password", nil, url.Values{"current": {temporary}, "next": {"a much better password"}, "_csrf": {csrfFrom(t, form)}})
	expectStatus(t, response, http.StatusFound)
	response, _ = user.get("/c/dev/")
	expectStatus(t, response, http.StatusOK)
}

func TestWrongCredentialsShowOneMessage(t *testing.T) {
	opts, _ := accounts(t)
	c := newClient(t, fakeBackend{}, opts)
	c.register(adminEmail, goodPass)
	other := newClient(t, fakeBackend{}, opts)
	for _, attempt := range [][2]string{{adminEmail, "wrong password!"}, {"nobody@example.org", goodPass}} {
		response := other.signInAs(attempt[0], attempt[1])
		if got := location(t, response); got != "/login" {
			t.Fatalf("Location = %q", got)
		}
		if _, page := other.get("/login"); !strings.Contains(page, "invalid email or password") {
			t.Errorf("message missing for %v", attempt)
		}
	}
}

func TestRegistrationValidationShowsAMessage(t *testing.T) {
	opts, _ := accounts(t)
	c := newClient(t, fakeBackend{}, opts)
	response := c.register("not-an-email", goodPass)
	if got := location(t, response); got != "/register" {
		t.Fatalf("Location = %q", got)
	}
	if _, page := c.get("/register"); !strings.Contains(page, "valid email") {
		t.Errorf("page = %s", page)
	}
}

func TestSignInAndRegisterNeedCSRF(t *testing.T) {
	opts, _ := accounts(t)
	c := newClient(t, fakeBackend{}, opts)
	for _, path := range []string{"/login", "/register"} {
		c.get(path)
		response, _ := c.do(http.MethodPost, path, nil, url.Values{"email": {adminEmail}, "password": {goodPass}})
		expectStatus(t, response, http.StatusForbidden)
	}
	if _, users := newClient(t, fakeBackend{}, opts).get("/login"); users == "" {
		t.Fatal("empty page")
	}
}

func TestLogoutNeedsPostAndEndsTheSession(t *testing.T) {
	c, _, _ := signedInAdmin(t)
	response, _ := c.get("/logout")
	expectStatus(t, response, http.StatusMethodNotAllowed)
	response, _ = c.do(http.MethodPost, "/logout", hxHeaders(t, c), nil)
	expectStatus(t, response, http.StatusFound)
	response, _ = c.get("/")
	expectStatus(t, response, http.StatusFound)
}

func TestSignInIssuesANewSessionID(t *testing.T) {
	opts, service := accounts(t)
	_, _ = service.Register(adminEmail, goodPass)
	c := newClient(t, fakeBackend{}, opts)
	c.get("/login")
	base, _ := url.Parse(c.server.URL)
	before := c.http.Jar.Cookies(base)
	c.signInAs(adminEmail, goodPass)
	after := c.http.Jar.Cookies(base)
	if len(before) != 1 || len(after) != 1 || before[0].Value == after[0].Value {
		t.Fatalf("session cookie not rotated: %v -> %v", before, after)
	}
	response, _ := newClient(t, fakeBackend{}, opts).get("/login")
	cookies := response.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookies = %+v", cookies)
	}
}

func TestSignInRateLimit(t *testing.T) {
	now := time.Now()
	opts, _ := accounts(t)
	opts.Now = func() time.Time { return now }
	c := newClient(t, fakeBackend{}, opts)
	_, page := c.get("/login")
	form := url.Values{"email": {adminEmail}, "password": {"wrong password!"}, "_csrf": {csrfFrom(t, page)}}
	for attempt := 1; attempt <= 10; attempt++ {
		response, _ := c.do(http.MethodPost, "/login", nil, form)
		expectStatus(t, response, http.StatusFound)
	}
	response, _ := c.do(http.MethodPost, "/login", nil, form)
	expectStatus(t, response, http.StatusTooManyRequests)
	now = now.Add(16 * time.Minute)
	response, _ = c.do(http.MethodPost, "/login", nil, form)
	expectStatus(t, response, http.StatusFound)
}

func TestBaseURLRedirectsStayOnTheConfiguredBase(t *testing.T) {
	opts, _ := accounts(t)
	opts.BaseURL = "/mongo/"
	c := newClient(t, fakeBackend{}, opts)
	response, _ := c.get("/mongo/")
	expectStatus(t, response, http.StatusFound)
	if got := location(t, response); got != "/mongo/login" {
		t.Fatalf("Location = %q", got)
	}
	_, page := c.get("/mongo/login")
	_ = csrfFrom(t, page)
	for _, attempt := range []string{"//evil.example.com/x", "/%2f%2fevil.example.com/x", "/mongo/..//evil.example.com"} {
		response, _ := c.get(attempt)
		// A redirect may clean the path, but must stay a same-host absolute path.
		if loc := location(t, response); loc != "" && (!strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//")) {
			t.Fatalf("%s redirected off-host to %q", attempt, loc)
		}
	}
}

func TestConnectionAccessIsCheckedForEveryRoute(t *testing.T) {
	opts, _ := accounts(t)
	c := newClient(t, fakeBackend{deny: map[string]bool{"secret": true}}, opts)
	c.register(adminEmail, goodPass)
	for _, path := range []string{
		"/c/secret/", "/c/secret/db/app", "/c/secret/db/app/things", "/c/secret/db/app/things/5",
		"/c/secret/db/app/things/export", "/c/secret/gridfs/app/fs", "/c/secret/gridfs/app/fs/1",
	} {
		response, _ := c.get(path)
		expectStatus(t, response, http.StatusNotFound)
	}
	h := hxHeaders(t, c)
	for _, call := range []struct{ method, path string }{
		{http.MethodPost, "/c/secret/ping"}, {http.MethodPost, "/c/secret/"}, {http.MethodDelete, "/c/secret/db/app"},
		{http.MethodPost, "/c/secret/db/app/things"}, {http.MethodPut, "/c/secret/db/app/things/5"},
		{http.MethodDelete, "/c/secret/db/app/things/5"}, {http.MethodPost, "/c/secret/copy"},
		{http.MethodDelete, "/c/secret/gridfs/app/fs/1"},
	} {
		response, _ := c.do(call.method, call.path, h, url.Values{})
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", call.method, call.path, response.StatusCode)
		}
	}
	response, _ := c.get("/c/allowed/")
	expectStatus(t, response, http.StatusOK)
}

func TestCopyTargetMustBeUsable(t *testing.T) {
	opts, _ := accounts(t)
	var writes []string
	c := newClient(t, fakeBackend{deny: map[string]bool{"secret": true}, writes: &writes}, opts)
	c.register(adminEmail, goodPass)
	response, _ := c.do(http.MethodPost, "/c/dev/copy", hxHeaders(t, c), url.Values{"sourceDB": {"app"}, "destConn": {"secret"}, "destDB": {"x"}})
	expectStatus(t, response, http.StatusBadRequest)
	if len(writes) != 0 {
		t.Errorf("copy started: %v", writes)
	}
}

func TestAdminConnectionsPageIsAdminOnly(t *testing.T) {
	opts, service := accounts(t)
	admin := newClient(t, fakeBackend{connections: []config.Connection{{Name: "alice-db", URI: "mongodb://u:pw@h:1"}}}, opts)
	admin.register(adminEmail, goodPass)
	response, body := admin.get("/admin/connections")
	expectStatus(t, response, http.StatusOK)
	if !strings.Contains(body, "alice-db") || strings.Contains(body, "pw@") || !strings.Contains(body, "from=admin") {
		t.Errorf("body = %s", body)
	}

	user := newClient(t, fakeBackend{}, opts)
	user.register(userEmail, goodPass)
	for _, u := range mustUsers(t, service) {
		if u.Email == userEmail {
			_ = service.Approve(mustAdmin(t, service), u.ID)
		}
	}
	user.signInAs(userEmail, goodPass)
	response, _ = user.get("/admin/connections")
	expectStatus(t, response, http.StatusForbidden)
}

func TestSignInBodiesAreCapped(t *testing.T) {
	opts, _ := accounts(t)
	c := newClient(t, fakeBackend{}, opts)
	_, page := c.get("/login")
	huge := strings.Repeat("a", 2<<20)
	response, _ := c.do(http.MethodPost, "/login", nil, url.Values{"email": {"a@b.c"}, "password": {huge}, "_csrf": {csrfFrom(t, page)}})
	if response.StatusCode == http.StatusFound || response.StatusCode == http.StatusOK {
		t.Errorf("a 2 MiB sign-in body was accepted: %d", response.StatusCode)
	}
}

// anotherDevice is a second browser talking to the same server.
func anotherDevice(c *client) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: c.t, server: c.server, http: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func TestPasswordChangeEndsTheOtherSessions(t *testing.T) {
	first, _, _ := signedInAdmin(t)
	second := anotherDevice(first)
	expectStatus(t, second.signInAs(adminEmail, goodPass), http.StatusFound)
	if response, _ := second.get("/"); response.StatusCode != http.StatusOK {
		t.Fatalf("second device is not signed in: %d", response.StatusCode)
	}
	_, form := first.get("/account")
	response, _ := first.do(http.MethodPost, "/account/password", nil, url.Values{"current": {goodPass}, "next": {"a much better password"}, "_csrf": {csrfFrom(t, form)}})
	expectStatus(t, response, http.StatusFound)
	if response, _ := first.get("/"); response.StatusCode != http.StatusOK {
		t.Errorf("the device that changed the password was signed out: %d", response.StatusCode)
	}
	if response, _ := second.get("/"); response.StatusCode != http.StatusFound || location(t, response) != "/login" {
		t.Errorf("the other device is still signed in: %d %s", response.StatusCode, location(t, response))
	}
}

func TestRegisteringATakenAddressLooksLikeSuccess(t *testing.T) {
	c, _, _ := signedInAdmin(t)
	stranger := anotherDevice(c)
	taken := stranger.register(adminEmail, goodPass)
	fresh := anotherDevice(c).register("new@example.org", goodPass)
	if taken.StatusCode != fresh.StatusCode || location(t, taken) != location(t, fresh) {
		t.Errorf("taken: %d %s, fresh: %d %s", taken.StatusCode, location(t, taken), fresh.StatusCode, location(t, fresh))
	}
	_, page := stranger.get("/login")
	if strings.Contains(strings.ToLower(page), "already") {
		t.Errorf("the answer reveals the account: %s", page)
	}
}

func TestLogoutDeletesTheCookie(t *testing.T) {
	c, _, _ := signedInAdmin(t)
	_, page := c.get("/account")
	response, _ := c.do(http.MethodPost, "/logout", nil, url.Values{"_csrf": {csrfFrom(t, page)}})
	cleared := false
	for _, cookie := range response.Cookies() {
		cleared = cleared || (cookie.Name == "datahelmsman.sid" && cookie.MaxAge < 0)
	}
	if !cleared {
		t.Errorf("no cookie-deleting header: %v", response.Header["Set-Cookie"])
	}
}
