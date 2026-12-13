package auth_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

// cheap keeps the tests fast; the production default is DefaultParams.
var cheap = auth.Params{Memory: 8, Time: 1, Threads: 1}

func newService(t *testing.T, allowRegistration bool) *auth.Service {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service, err := auth.New(db, auth.Options{Params: cheap, AllowRegistration: allowRegistration})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

const password = "correct horse battery"

func TestRegistrationApprovalAndSignIn(t *testing.T) {
	service := newService(t, true)
	admin, err := service.Register("Admin@Example.org", password)
	if err != nil || admin.Role != store.RoleAdmin || admin.Status != store.StatusActive {
		t.Fatalf("admin = %+v, %v", admin, err)
	}
	user, err := service.Register("user@example.org", password)
	if err != nil || user.Status != store.StatusPending {
		t.Fatalf("user = %+v, %v", user, err)
	}
	if _, err := service.Authenticate("user@example.org", password); !errors.Is(err, auth.ErrPending) {
		t.Errorf("pending sign-in = %v", err)
	}
	if err := service.Approve(user, user.ID); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("self-approval = %v", err)
	}
	if err := service.Approve(admin, user.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := service.Authenticate(" user@EXAMPLE.org ", password); err != nil || got.ID != user.ID {
		t.Errorf("sign-in = %+v, %v", got, err)
	}
	if err := service.Disable(admin, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate("user@example.org", password); !errors.Is(err, auth.ErrDisabled) {
		t.Errorf("disabled sign-in = %v", err)
	}
}

func TestWrongPasswordAndUnknownEmailLookAlike(t *testing.T) {
	service := newService(t, true)
	_, _ = service.Register("a@example.org", password)
	_, wrong := service.Authenticate("a@example.org", "wrong password!")
	_, unknown := service.Authenticate("nobody@example.org", password)
	if !errors.Is(wrong, auth.ErrInvalidCredentials) || wrong.Error() != unknown.Error() {
		t.Errorf("wrong = %v, unknown = %v", wrong, unknown)
	}
}

func TestPendingStateIsOnlyRevealedAfterCorrectPassword(t *testing.T) {
	service := newService(t, true)
	_, _ = service.Register("a@example.org", password)
	_, _ = service.Register("b@example.org", password)
	if _, err := service.Authenticate("b@example.org", "wrong password!"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("err = %v", err)
	}
}

func TestValidation(t *testing.T) {
	service := newService(t, true)
	for _, email := range []string{"", "nope", "a@b", "Name <a@b.org>", "a@b.org, c@d.org", strings.Repeat("a", 250) + "@b.org"} {
		if _, err := service.Register(email, password); !errors.Is(err, auth.ErrInvalidEmail) {
			t.Errorf("email %q: %v", email, err)
		}
	}
	if _, err := service.Register("a@b.org", "short"); !errors.Is(err, auth.ErrWeakPassword) {
		t.Errorf("short password: %v", err)
	}
	_, _ = service.Register("a@b.org", password)
	if _, err := service.Register("A@B.org", password); !errors.Is(err, auth.ErrEmailTaken) {
		t.Errorf("duplicate: %v", err)
	}
}

func TestClosedRegistrationStillAllowsTheFirstAdmin(t *testing.T) {
	service := newService(t, false)
	if _, err := service.Register("first@example.org", password); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Register("second@example.org", password); !errors.Is(err, auth.ErrRegistrationClosed) {
		t.Errorf("err = %v", err)
	}
}

func TestAdminOperations(t *testing.T) {
	service := newService(t, true)
	admin, _ := service.Register("a@example.org", password)
	user, _ := service.Register("u@example.org", password)
	_ = service.Approve(admin, user.ID)
	user, _ = service.User(user.ID)

	if _, err := service.Users(user); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("users as user = %v", err)
	}
	if err := service.SetRole(admin, user.ID, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := service.SetRole(admin, admin.ID, store.RoleUser); err != nil {
		t.Errorf("demoting with a second admin present: %v", err)
	}
	// admin is now a plain user; the former user is the only admin.
	only, _ := service.User(user.ID)
	if err := service.Disable(only, only.ID); !errors.Is(err, auth.ErrLastAdmin) {
		t.Errorf("disabling the last admin = %v", err)
	}
	if err := service.SetRole(only, only.ID, "root"); err == nil {
		t.Error("unknown role accepted")
	}
	if err := service.Delete(only, admin.ID); err != nil {
		t.Errorf("delete = %v", err)
	}
}

func TestResetAndChangePassword(t *testing.T) {
	service := newService(t, true)
	admin, _ := service.Register("a@example.org", password)
	user, _ := service.Register("u@example.org", password)
	_ = service.Approve(admin, user.ID)

	temporary, err := service.ResetPassword(admin, user.ID)
	if err != nil || len(temporary) != 16 {
		t.Fatalf("temporary = %q, %v", temporary, err)
	}
	if _, err := service.Authenticate("u@example.org", password); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("old password still works: %v", err)
	}
	signedIn, err := service.Authenticate("u@example.org", temporary)
	if err != nil || !signedIn.MustChangePassword {
		t.Fatalf("temporary sign-in = %+v, %v", signedIn, err)
	}
	if err := service.ChangePassword(user.ID, "wrong password!", "a brand new password"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("wrong current = %v", err)
	}
	if err := service.ChangePassword(user.ID, temporary, "short"); !errors.Is(err, auth.ErrWeakPassword) {
		t.Errorf("weak new = %v", err)
	}
	if err := service.ChangePassword(user.ID, temporary, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	if got, err := service.Authenticate("u@example.org", "a brand new password"); err != nil || got.MustChangePassword {
		t.Errorf("after change = %+v, %v", got, err)
	}
	if _, err := service.ResetPassword(signedIn, admin.ID); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("reset by user = %v", err)
	}
}
