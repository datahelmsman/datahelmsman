package auth_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/auth/authtest"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

const (
	rpID   = "localhost"
	origin = "http://localhost:8081"
)

func newAuthenticator(t *testing.T) *authtest.Authenticator { return authtest.New(t, rpID, origin) }

func request(body []byte) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
}

func passkeyService(t *testing.T) (*auth.Service, store.User) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service, err := auth.New(db, auth.Options{
		Params: auth.Params{Memory: 8, Time: 1, Threads: 1}, AllowRegistration: true,
		WebAuthn: &auth.WebAuthnConfig{RPID: rpID, Name: "test", Origins: []string{origin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	user, err := service.Register("a@example.org", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	return service, user
}

func addPasskey(t *testing.T, service *auth.Service, user store.User, device *authtest.Authenticator, name string) {
	t.Helper()
	options, state, err := service.BeginPasskeyRegistration(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.FinishPasskeyRegistration(user.ID, state, name, request(device.Register(t, options))); err != nil {
		t.Fatalf("register: %v", err)
	}
}

func TestPasskeyRegistrationAndSignIn(t *testing.T) {
	service, user := passkeyService(t)
	device := newAuthenticator(t)
	addPasskey(t, service, user, device, "laptop")

	got, _ := service.User(user.ID)
	if len(got.Passkeys) != 1 || got.Passkeys[0].Name != "laptop" || got.Passkeys[0].ID != device.CredentialID() {
		t.Fatalf("stored = %+v", got.Passkeys)
	}

	options, state, err := service.BeginPasskeyLogin()
	if err != nil {
		t.Fatal(err)
	}
	signedIn, err := service.FinishPasskeyLogin(state, request(device.Assert(t, options, user.ID)))
	if err != nil || signedIn.ID != user.ID {
		t.Fatalf("sign-in = %+v, %v", signedIn, err)
	}
	if got, _ = service.User(user.ID); got.Passkeys[0].LastUsedAt.IsZero() {
		t.Error("last use not recorded")
	}
	// A second sign-in with a higher counter works.
	options, state, _ = service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(device.Assert(t, options, user.ID))); err != nil {
		t.Errorf("second sign-in: %v", err)
	}
}

func TestPasskeyLoginRefusesWrongChallengeSignatureAndUnknownKeys(t *testing.T) {
	service, user := passkeyService(t)
	device := newAuthenticator(t)
	addPasskey(t, service, user, device, "laptop")

	// A response built for another challenge.
	otherOptions, _, _ := service.BeginPasskeyLogin()
	_, state, _ := service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(device.Assert(t, otherOptions, user.ID))); !errors.Is(err, auth.ErrPasskeyFailed) {
		t.Errorf("wrong challenge = %v", err)
	}
	// A device that was never registered.
	options, state, _ := service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(newAuthenticator(t).Assert(t, options, user.ID))); !errors.Is(err, auth.ErrPasskeyFailed) {
		t.Errorf("unknown device = %v", err)
	}
	// The right device signing with a different key.
	forged := device.Forged(t)
	options, state, _ = service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(forged.Assert(t, options, user.ID))); !errors.Is(err, auth.ErrPasskeyFailed) {
		t.Errorf("forged signature = %v", err)
	}
	// Garbage state.
	if _, err := service.FinishPasskeyLogin([]byte("nope"), request(device.Assert(t, options, user.ID))); !errors.Is(err, auth.ErrPasskeyFailed) {
		t.Errorf("bad state = %v", err)
	}
}

func TestPasskeySignInRespectsAccountStatus(t *testing.T) {
	service, admin := passkeyService(t)
	other, _ := service.Register("b@example.org", "correct horse battery")
	device := newAuthenticator(t)
	addPasskey(t, service, other, device, "phone") // a pending user may enrol but not sign in

	options, state, _ := service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(device.Assert(t, options, other.ID))); !errors.Is(err, auth.ErrPending) {
		t.Errorf("pending = %v", err)
	}
	_ = service.Approve(admin, other.ID)
	_ = service.Disable(admin, other.ID)
	options, state, _ = service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(device.Assert(t, options, other.ID))); !errors.Is(err, auth.ErrDisabled) {
		t.Errorf("disabled = %v", err)
	}
}

func TestPasskeyNamesAndDeletion(t *testing.T) {
	service, user := passkeyService(t)
	device := newAuthenticator(t)
	options, state, _ := service.BeginPasskeyRegistration(user.ID)
	if err := service.FinishPasskeyRegistration(user.ID, state, "  ", request(device.Register(t, options))); !errors.Is(err, auth.ErrPasskeyName) {
		t.Errorf("empty name = %v", err)
	}
	addPasskey(t, service, user, device, "laptop")

	// The same device cannot be enrolled twice.
	options, state, _ = service.BeginPasskeyRegistration(user.ID)
	if err := service.FinishPasskeyRegistration(user.ID, state, "again", request(device.Register(t, options))); err == nil {
		t.Error("duplicate passkey accepted")
	}
	if err := service.DeletePasskey(user.ID, "nope"); !errors.Is(err, auth.ErrNoPasskeys) {
		t.Errorf("delete unknown = %v", err)
	}
	if err := service.DeletePasskey(user.ID, device.CredentialID()); err != nil {
		t.Fatal(err)
	}
	if got, _ := service.User(user.ID); len(got.Passkeys) != 0 {
		t.Error("not deleted")
	}
	options, state, _ = service.BeginPasskeyLogin()
	if _, err := service.FinishPasskeyLogin(state, request(device.Assert(t, options, user.ID))); err == nil {
		t.Error("deleted passkey still signs in")
	}
}

func TestAdminResetRemovesPasskeysToo(t *testing.T) {
	service, admin := passkeyService(t)
	other, _ := service.Register("b@example.org", "correct horse battery")
	addPasskey(t, service, other, newAuthenticator(t), "phone")
	if err := service.ResetSecondFactor(admin, other.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := service.User(other.ID); len(got.Passkeys) != 0 {
		t.Error("passkeys kept")
	}
}

func TestPasskeysAreOffWithoutConfiguration(t *testing.T) {
	service := newService(t, true)
	if service.PasskeysAvailable() {
		t.Error("available without config")
	}
	if _, _, err := service.BeginPasskeyLogin(); !errors.Is(err, auth.ErrNoPasskeys) {
		t.Errorf("err = %v", err)
	}
}
