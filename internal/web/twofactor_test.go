package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

// withTOTP registers the admin, turns two-factor on through the service and
// returns the TOTP secret and the recovery codes.
func withTOTP(t *testing.T) (opts web.Options, service *auth.Service, secretText string, recovery []string) {
	t.Helper()
	opts, service = accounts(t)
	user, err := service.Register(adminEmail, goodPass)
	if err != nil {
		t.Fatal(err)
	}
	secretText, _, err = service.BeginTOTP(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	recovery, err = service.EnableTOTP(user.ID, codeAt(t, secretText, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	return opts, service, secretText, recovery
}

func codeAt(t *testing.T, secretText string, at time.Time) string {
	t.Helper()
	code, err := totp.GenerateCodeCustom(secretText, at, totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// nextCode is valid now but newer than the code used during setup.
func nextCode(t *testing.T, secretText string) string {
	return codeAt(t, secretText, time.Now().Add(30*time.Second))
}

func (c *client) submitCode(code string) *http.Response {
	c.t.Helper()
	_, page := c.get("/login/2fa")
	response, _ := c.do(http.MethodPost, "/login/2fa", nil, url.Values{"code": {code}, "_csrf": {csrfFrom(c.t, page)}})
	return response
}

func TestPasswordAloneIsNotEnoughWithTwoFactor(t *testing.T) {
	opts, _, secretText, _ := withTOTP(t)
	c := newClient(t, fakeBackend{}, opts)
	response := c.signInAs(adminEmail, goodPass)
	if got := location(t, response); got != "/login/2fa" {
		t.Fatalf("Location = %q", got)
	}
	response, _ = c.get("/")
	expectStatus(t, response, http.StatusFound) // still not signed in
	if got := location(t, response); got != "/login" {
		t.Errorf("Location = %q", got)
	}

	response = c.submitCode("000000")
	if got := location(t, response); got != "/login/2fa" {
		t.Errorf("wrong code Location = %q", got)
	}
	if _, page := c.get("/login/2fa"); !strings.Contains(page, "not valid") {
		t.Errorf("no message: %s", page)
	}
	response = c.submitCode(nextCode(t, secretText))
	if got := location(t, response); got != "/" {
		t.Fatalf("right code Location = %q", got)
	}
	response, _ = c.get("/")
	expectStatus(t, response, http.StatusOK)
}

func TestSecondFactorPageNeedsAPasswordFirst(t *testing.T) {
	opts, _, _, _ := withTOTP(t)
	c := newClient(t, fakeBackend{}, opts)
	response, _ := c.get("/login/2fa")
	if got := location(t, response); got != "/login" {
		t.Errorf("Location = %q", got)
	}
	_, page := c.get("/login")
	response, _ = c.do(http.MethodPost, "/login/2fa", nil, url.Values{"code": {"123456"}, "_csrf": {csrfFrom(t, page)}})
	if got := location(t, response); got != "/login" {
		t.Errorf("POST without pending Location = %q", got)
	}
}

func TestTooManyWrongCodesRequireThePasswordAgain(t *testing.T) {
	opts, _, _, _ := withTOTP(t)
	c := newClient(t, fakeBackend{}, opts)
	c.signInAs(adminEmail, goodPass)
	var last string
	for range 5 {
		last = location(t, c.submitCode("000000"))
	}
	if last != "/login" {
		t.Fatalf("after 5 failures Location = %q", last)
	}
	response, _ := c.get("/login/2fa")
	if got := location(t, response); got != "/login" {
		t.Errorf("pending state survived: %q", got)
	}
}

func TestRecoveryCodeSignsInOnce(t *testing.T) {
	opts, _, _, recovery := withTOTP(t)
	c := newClient(t, fakeBackend{}, opts)
	c.signInAs(adminEmail, goodPass)
	if got := location(t, c.submitCode(recovery[0])); got != "/" {
		t.Fatalf("Location = %q", got)
	}
	other := newClient(t, fakeBackend{}, opts)
	other.signInAs(adminEmail, goodPass)
	if got := location(t, other.submitCode(recovery[0])); got != "/login/2fa" {
		t.Errorf("reused recovery code Location = %q", got)
	}
}

func TestEnablingTwoFactorThroughTheUI(t *testing.T) {
	c, _, service := signedInAdmin(t)
	h := hxHeaders(t, c)
	_, account := c.get("/account")
	if !strings.Contains(account, "Set up two-factor authentication") {
		t.Fatalf("no setup button: %s", account)
	}
	response, page := c.do(http.MethodPost, "/account/2fa/setup", h, nil)
	expectStatus(t, response, http.StatusOK)
	secretMatch := regexp.MustCompile(`<code>([A-Z2-7]+)</code>`).FindStringSubmatch(page)
	if secretMatch == nil || !strings.Contains(page, "<svg") {
		t.Fatalf("setup page lacks secret or QR: %s", page)
	}

	response, _ = c.do(http.MethodPost, "/account/2fa/enable", h, url.Values{"code": {"000000"}})
	if got := response.Header.Get("HX-Redirect"); got != "/account" {
		t.Errorf("wrong code HX-Redirect = %q", got)
	}
	response, page = c.do(http.MethodPost, "/account/2fa/enable", h, url.Values{"code": {codeAt(t, secretMatch[1], time.Now())}})
	expectStatus(t, response, http.StatusOK)
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if n := len(regexp.MustCompile(`<code>[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}</code>`).FindAllString(page, -1)); n != 10 {
		t.Errorf("recovery codes shown = %d", n)
	}
	user := mustAdmin(t, service)
	if !user.TOTPEnabled {
		t.Fatal("not enabled")
	}
	if _, account = c.get("/account"); !strings.Contains(account, "Unused recovery codes: 10") {
		t.Errorf("account page = %s", account)
	}

	c.do(http.MethodPost, "/account/2fa/disable", h, url.Values{"password": {"wrong password!"}})
	if user = mustAdmin(t, service); !user.TOTPEnabled {
		t.Error("disabled with a wrong password")
	}
	response, _ = c.do(http.MethodPost, "/account/2fa/disable", h, url.Values{"password": {goodPass}})
	expectStatus(t, response, http.StatusOK)
	if user = mustAdmin(t, service); user.TOTPEnabled {
		t.Error("still enabled")
	}
}

func TestAdminResetsAnotherUsersTwoFactor(t *testing.T) {
	opts, service := accounts(t)
	admin := newClient(t, fakeBackend{}, opts)
	admin.register(adminEmail, goodPass)
	other, err := service.Register(userEmail, goodPass)
	if err != nil {
		t.Fatal(err)
	}
	_ = service.Approve(mustAdmin(t, service), other.ID)
	secretText, _, _ := service.BeginTOTP(other.ID)
	if _, err := service.EnableTOTP(other.ID, codeAt(t, secretText, time.Now())); err != nil {
		t.Fatal(err)
	}
	_, users := admin.get("/admin/users")
	if !strings.Contains(users, "Reset 2FA") {
		t.Fatalf("no reset button: %s", users)
	}
	response, _ := admin.do(http.MethodPost, "/admin/users/"+other.ID+"/reset-2fa", hxHeaders(t, admin), nil)
	expectStatus(t, response, http.StatusOK)
	if got, _ := service.User(other.ID); got.TOTPEnabled {
		t.Error("2FA still on")
	}
}

func TestSecondFactorRoutesAreRateLimited(t *testing.T) {
	now := time.Now()
	opts, _, _, _ := withTOTP(t)
	opts.Now = func() time.Time { return now }
	c := newClient(t, fakeBackend{}, opts)
	c.signInAs(adminEmail, goodPass)
	_, page := c.get("/login/2fa")
	form := url.Values{"code": {"000000"}, "_csrf": {csrfFrom(t, page)}}
	var status int
	for range 12 {
		response, _ := c.do(http.MethodPost, "/login/2fa", nil, form)
		status = response.StatusCode
	}
	if status != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", status)
	}
}
