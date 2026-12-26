package auth

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

// Errors reported to callers; the web layer decides what to show.
var (
	ErrInvalidEmail       = errors.New("enter a valid email address")
	ErrWeakPassword       = errors.New("the password must have 10 to 128 characters")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrPending            = errors.New("your account is waiting for approval by an admin")
	ErrDisabled           = errors.New("your account is disabled")
	ErrForbidden          = errors.New("admin rights required")
	ErrRegistrationClosed = errors.New("registration is closed")
	ErrEmailTaken         = store.ErrEmailTaken
	ErrUserNotFound       = store.ErrUserNotFound
	ErrLastAdmin          = store.ErrLastAdmin
)

// Options configure a Service.
type Options struct {
	// Params are the Argon2id costs; the zero value means DefaultParams.
	Params Params
	// AllowRegistration lets anyone create a pending account. Without it
	// only the very first account (the admin) can be created.
	AllowRegistration bool
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Box seals secrets such as TOTP keys. Without it two-factor
	// authentication is unavailable.
	Box *secret.Box
	// WebAuthn enables passkeys; nil disables them.
	WebAuthn *WebAuthnConfig
}

// Service is the account use cases.
type Service struct {
	store *store.Store
	opts  Options
	// dummy is verified against when the email is unknown, so sign-in takes
	// the same time either way.
	dummy string
	wa    *webauthn.WebAuthn
}

// New returns a Service on top of s.
func New(s *store.Store, opts Options) (*Service, error) {
	if opts.Params == (Params{}) {
		opts.Params = DefaultParams
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	dummy, err := hashPassword("not a real password", opts.Params)
	if err != nil {
		return nil, err
	}
	service := &Service{store: s, opts: opts, dummy: dummy}
	if opts.WebAuthn != nil {
		if service.wa, err = webauthn.New(&webauthn.Config{
			RPID: opts.WebAuthn.RPID, RPDisplayName: opts.WebAuthn.Name, RPOrigins: opts.WebAuthn.Origins,
		}); err != nil {
			return nil, fmt.Errorf("configure passkeys: %w", err)
		}
	}
	return service, nil
}

func normalizeEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 || !strings.Contains(email[strings.LastIndex(email, "@"):], ".") {
		return "", ErrInvalidEmail
	}
	return email, nil
}

func checkPassword(password string) error {
	if n := len([]rune(password)); n < 10 || n > 128 {
		return ErrWeakPassword
	}
	return nil
}

// Register creates an account: the first one becomes the active admin, all
// others wait for approval.
func (s *Service) Register(email, password string) (store.User, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return store.User{}, err
	}
	if err := checkPassword(password); err != nil {
		return store.User{}, err
	}
	if !s.opts.AllowRegistration {
		users, err := s.store.Users()
		if err != nil {
			return store.User{}, err
		}
		for _, user := range users {
			if user.IsAdmin() {
				return store.User{}, ErrRegistrationClosed
			}
		}
	}
	hash, err := hashPassword(password, s.opts.Params)
	if err != nil {
		return store.User{}, err
	}
	return s.store.CreateUser(store.User{Email: email, PasswordHash: hash, CreatedAt: s.opts.Now().UTC()})
}

// Authenticate checks the password first and only then reveals the account
// state, so the response does not tell strangers which emails are registered.
func (s *Service) Authenticate(email, password string) (store.User, error) {
	user, err := s.store.UserByEmail(strings.TrimSpace(email))
	if errors.Is(err, store.ErrUserNotFound) {
		_, _ = verifyPassword(password, s.dummy)
		return store.User{}, ErrInvalidCredentials
	}
	if err != nil {
		return store.User{}, err
	}
	ok, err := verifyPassword(password, user.PasswordHash)
	if err != nil || !ok {
		return store.User{}, ErrInvalidCredentials
	}
	switch user.Status {
	case store.StatusPending:
		return store.User{}, ErrPending
	case store.StatusDisabled:
		return store.User{}, ErrDisabled
	}
	return user, nil
}

// User returns an account by id.
func (s *Service) User(id string) (store.User, error) { return s.store.User(id) }

func requireAdmin(actor store.User) error {
	if !actor.IsAdmin() {
		return ErrForbidden
	}
	return nil
}

// Users lists all accounts for an admin.
func (s *Service) Users(actor store.User) ([]store.User, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	return s.store.Users()
}

// Approve activates a pending or disabled account.
func (s *Service) Approve(actor store.User, id string) error {
	return s.change(actor, id, func(u *store.User) error { u.Status = store.StatusActive; return nil })
}

// Disable blocks an account from signing in.
func (s *Service) Disable(actor store.User, id string) error {
	return s.change(actor, id, func(u *store.User) error { u.Status = store.StatusDisabled; return nil })
}

// SetRole makes an account admin or user.
func (s *Service) SetRole(actor store.User, id string, role store.Role) error {
	if role != store.RoleAdmin && role != store.RoleUser {
		return fmt.Errorf("unknown role %q", role)
	}
	return s.change(actor, id, func(u *store.User) error { u.Role = role; return nil })
}

// Delete removes an account.
func (s *Service) Delete(actor store.User, id string) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	return s.store.DeleteUser(id)
}

func (s *Service) change(actor store.User, id string, fn func(*store.User) error) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	_, err := s.store.UpdateUser(id, fn)
	return err
}

const tempAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// ResetPassword gives the account a random temporary password, returned once.
// The user has to choose a new one at the next sign-in.
func (s *Service) ResetPassword(actor store.User, id string) (string, error) {
	if err := requireAdmin(actor); err != nil {
		return "", err
	}
	temporary := make([]byte, 16)
	for i := range temporary {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(tempAlphabet))))
		if err != nil {
			return "", fmt.Errorf("read randomness: %w", err)
		}
		temporary[i] = tempAlphabet[n.Int64()]
	}
	hash, err := hashPassword(string(temporary), s.opts.Params)
	if err != nil {
		return "", err
	}
	_, err = s.store.UpdateUser(id, func(u *store.User) error {
		u.PasswordHash, u.MustChangePassword = hash, true
		u.AgentTokenHash, u.AgentTokenAt = "", time.Time{}
		return nil
	})
	return string(temporary), err
}

// ChangePassword sets a new password after verifying the current one.
func (s *Service) ChangePassword(id, current, next string) error {
	user, err := s.store.User(id)
	if err != nil {
		return err
	}
	if ok, err := verifyPassword(current, user.PasswordHash); err != nil || !ok {
		return ErrInvalidCredentials
	}
	if err := checkPassword(next); err != nil {
		return err
	}
	hash, err := hashPassword(next, s.opts.Params)
	if err != nil {
		return err
	}
	_, err = s.store.UpdateUser(id, func(u *store.User) error {
		u.PasswordHash, u.MustChangePassword = hash, false
		return nil
	})
	return err
}

// FirstAdmin returns the oldest active admin, if there is one.
func (s *Service) FirstAdmin() (store.User, bool) {
	users, err := s.store.Users()
	if err != nil {
		return store.User{}, false
	}
	for _, user := range users {
		if user.IsAdmin() {
			return user, true
		}
	}
	return store.User{}, false
}
