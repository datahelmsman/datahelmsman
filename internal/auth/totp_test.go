package auth

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

type fixture struct {
	service *Service
	user    store.User
	now     *time.Time
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, _ := secret.NewBox(bytes.Repeat([]byte{5}, 32))
	now := time.Unix(1_700_000_000, 0)
	service, err := New(db, Options{Params: Params{Memory: 8, Time: 1, Threads: 1}, AllowRegistration: true, Box: box, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	user, err := service.Register("a@example.org", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	return fixture{service: service, user: user, now: &now}
}

func (f fixture) codeAt(t *testing.T, secretText string, at time.Time) string {
	t.Helper()
	code, err := totp.GenerateCodeCustom(secretText, at, totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (f fixture) enable(t *testing.T) (secretText string, recovery []string) {
	t.Helper()
	secretText, uri, err := f.service.BeginTOTP(f.user.ID)
	if err != nil || !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "issuer=go-mymongo-admin") {
		t.Fatalf("begin = %q, %q, %v", secretText, uri, err)
	}
	recovery, err = f.service.EnableTOTP(f.user.ID, f.codeAt(t, secretText, *f.now))
	if err != nil {
		t.Fatal(err)
	}
	return secretText, recovery
}

func TestMatchTOTPAgainstRFC6238Vector(t *testing.T) {
	// RFC 6238 appendix B, SHA-1, T=59s: 94287082 -> the six-digit code is 287082.
	service := &Service{opts: Options{Now: func() time.Time { return time.Unix(59, 0) }}}
	const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	if step := service.matchTOTP(rfcSecret, "287082"); step != 1 {
		t.Errorf("step = %d, want 1", step)
	}
	if step := service.matchTOTP(rfcSecret, "000000"); step != -1 {
		t.Errorf("wrong code step = %d", step)
	}
}

func TestEnableRequiresAValidCodeAndIssuesRecoveryCodes(t *testing.T) {
	f := newFixture(t)
	if _, err := f.service.EnableTOTP(f.user.ID, "123456"); !errors.Is(err, ErrNoSetup) {
		t.Errorf("without setup = %v", err)
	}
	secretText, _, _ := f.service.BeginTOTP(f.user.ID)
	if _, err := f.service.EnableTOTP(f.user.ID, "000000"); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("wrong code = %v", err)
	}
	if got, _ := f.service.User(f.user.ID); got.TOTPEnabled {
		t.Fatal("enabled by a wrong code")
	}
	codes, err := f.service.EnableTOTP(f.user.ID, f.codeAt(t, secretText, *f.now))
	if err != nil || len(codes) != 10 {
		t.Fatalf("codes = %v, %v", codes, err)
	}
	for _, code := range codes {
		if len(code) != 14 || strings.Count(code, "-") != 2 {
			t.Errorf("recovery code format: %q", code)
		}
	}
	got, _ := f.service.User(f.user.ID)
	if !got.TOTPEnabled || strings.Contains(got.TOTPSecret, secretText) || len(got.RecoveryHashes) != 10 {
		t.Errorf("stored user = %+v (secret must be sealed, codes hashed)", got)
	}
	for _, code := range codes {
		if strings.Contains(strings.Join(got.RecoveryHashes, ","), code) {
			t.Error("recovery code stored in clear text")
		}
	}
	if _, _, err := f.service.BeginTOTP(f.user.ID); !errors.Is(err, ErrAlreadyOn) {
		t.Errorf("second begin = %v", err)
	}
}

func TestTOTPCodeWorksOnceAndWithOneStepOfDrift(t *testing.T) {
	f := newFixture(t)
	secretText, _ := f.enable(t)
	*f.now = f.now.Add(60 * time.Second) // enabling consumed the first step
	code := f.codeAt(t, secretText, *f.now)
	if err := f.service.VerifySecondFactor(f.user.ID, code); err != nil {
		t.Fatalf("valid code: %v", err)
	}
	if err := f.service.VerifySecondFactor(f.user.ID, code); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("replayed code = %v", err)
	}
	// A code from the previous step is older than the one just used.
	if err := f.service.VerifySecondFactor(f.user.ID, f.codeAt(t, secretText, f.now.Add(-30*time.Second))); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("older step = %v", err)
	}
	// The next step's code (phone clock slightly ahead) is accepted.
	if err := f.service.VerifySecondFactor(f.user.ID, f.codeAt(t, secretText, f.now.Add(30*time.Second))); err != nil {
		t.Errorf("one step ahead = %v", err)
	}
	if err := f.service.VerifySecondFactor(f.user.ID, " "); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("empty = %v", err)
	}
}

func TestRecoveryCodesAreSingleUse(t *testing.T) {
	f := newFixture(t)
	_, codes := f.enable(t)
	if err := f.service.VerifySecondFactor(f.user.ID, strings.ToUpper(codes[0])); err != nil {
		t.Fatalf("recovery code (upper case, as typed): %v", err)
	}
	if err := f.service.VerifySecondFactor(f.user.ID, codes[0]); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("reused recovery code = %v", err)
	}
	if err := f.service.VerifySecondFactor(f.user.ID, strings.ReplaceAll(codes[1], "-", " ")); err != nil {
		t.Errorf("separators are ignored: %v", err)
	}
	if got, _ := f.service.User(f.user.ID); RecoveryCodesLeft(got) != 8 {
		t.Errorf("left = %d", RecoveryCodesLeft(got))
	}
}

func TestDisableAndRegenerateNeedThePassword(t *testing.T) {
	f := newFixture(t)
	_, old := f.enable(t)
	if _, err := f.service.RegenerateRecoveryCodes(f.user.ID, "wrong password!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("regenerate wrong password = %v", err)
	}
	fresh, err := f.service.RegenerateRecoveryCodes(f.user.ID, "correct horse battery")
	if err != nil || len(fresh) != 10 {
		t.Fatalf("regenerate = %v, %v", fresh, err)
	}
	if err := f.service.VerifySecondFactor(f.user.ID, old[0]); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("old code still works: %v", err)
	}
	if err := f.service.DisableTOTP(f.user.ID, "wrong password!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("disable wrong password = %v", err)
	}
	if err := f.service.DisableTOTP(f.user.ID, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.service.User(f.user.ID)
	if got.TOTPEnabled || got.TOTPSecret != "" || len(got.RecoveryHashes) != 0 {
		t.Errorf("not cleared: %+v", got)
	}
	if err := f.service.VerifySecondFactor(f.user.ID, "123456"); !errors.Is(err, ErrNotEnabled) {
		t.Errorf("verify when off = %v", err)
	}
}

func TestAdminCanResetASecondFactor(t *testing.T) {
	f := newFixture(t) // a@example.org is the admin
	other, _ := f.service.Register("b@example.org", "correct horse battery")
	_ = f.service.Approve(f.user, other.ID)
	secretText, _, _ := f.service.BeginTOTP(other.ID)
	if _, err := f.service.EnableTOTP(other.ID, f.codeAt(t, secretText, *f.now)); err != nil {
		t.Fatal(err)
	}
	if err := f.service.ResetSecondFactor(other, other.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("self reset by non-admin = %v", err)
	}
	if err := f.service.ResetSecondFactor(f.user, other.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.service.User(other.ID); got.TOTPEnabled {
		t.Error("still enabled")
	}
}

func TestTOTPNeedsASecretBox(t *testing.T) {
	db, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	t.Cleanup(func() { _ = db.Close() })
	service, _ := New(db, Options{Params: Params{Memory: 8, Time: 1, Threads: 1}, AllowRegistration: true})
	user, _ := service.Register("a@example.org", "correct horse battery")
	if _, _, err := service.BeginTOTP(user.ID); !errors.Is(err, ErrNoSecretBox) {
		t.Errorf("err = %v", err)
	}
}
