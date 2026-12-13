package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/datahelmsman/datahelmsman/internal/store"
)

// WebAuthnConfig identifies this site to authenticators. RPID is the host
// name without port; Origins are the exact origins pages are served from.
type WebAuthnConfig struct {
	RPID    string
	Name    string
	Origins []string
}

// Errors of passkey handling.
var (
	ErrNoPasskeys    = errors.New("passkeys are not available")
	ErrPasskeyFailed = errors.New("the passkey could not be verified")
	ErrPasskeyName   = errors.New("give the passkey a name of up to 60 characters")
)

// PasskeysAvailable reports whether passkeys are configured.
func (s *Service) PasskeysAvailable() bool { return s.wa != nil }

// waUser adapts a stored user to the library's interface.
type waUser struct {
	user  store.User
	creds []webauthn.Credential
}

func (u waUser) WebAuthnID() []byte                         { return []byte(u.user.ID) }
func (u waUser) WebAuthnName() string                       { return u.user.Email }
func (u waUser) WebAuthnDisplayName() string                { return u.user.Email }
func (u waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func asWebAuthnUser(user store.User) (waUser, error) {
	creds := make([]webauthn.Credential, 0, len(user.Passkeys))
	for _, passkey := range user.Passkeys {
		var credential webauthn.Credential
		if err := json.Unmarshal(passkey.Credential, &credential); err != nil {
			return waUser{}, fmt.Errorf("decode passkey %q: %w", passkey.Name, err)
		}
		creds = append(creds, credential)
	}
	return waUser{user: user, creds: creds}, nil
}

func credentialID(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// BeginPasskeyRegistration starts adding a passkey. It returns the options
// for navigator.credentials.create() and an opaque state the caller keeps
// (in the session) until FinishPasskeyRegistration.
func (s *Service) BeginPasskeyRegistration(userID string) (options, state []byte, err error) {
	if s.wa == nil {
		return nil, nil, ErrNoPasskeys
	}
	user, err := s.store.User(userID)
	if err != nil {
		return nil, nil, err
	}
	adapted, err := asWebAuthnUser(user)
	if err != nil {
		return nil, nil, err
	}
	exclusions := make([]protocol.CredentialDescriptor, 0, len(adapted.creds))
	for _, credential := range adapted.creds {
		exclusions = append(exclusions, credential.Descriptor())
	}
	creation, session, err := s.wa.BeginRegistration(adapted,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(exclusions),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("begin passkey registration: %w", err)
	}
	return marshalPair(creation, session)
}

func marshalPair(options any, session *webauthn.SessionData) (optionsJSON, state []byte, err error) {
	if optionsJSON, err = json.Marshal(options); err != nil {
		return nil, nil, fmt.Errorf("encode options: %w", err)
	}
	if state, err = json.Marshal(session); err != nil {
		return nil, nil, fmt.Errorf("encode state: %w", err)
	}
	return optionsJSON, state, nil
}

// FinishPasskeyRegistration verifies the browser's answer and stores the
// passkey under name.
func (s *Service) FinishPasskeyRegistration(userID string, state []byte, name string, request *http.Request) error {
	if s.wa == nil {
		return ErrNoPasskeys
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return ErrPasskeyName
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(state, &session); err != nil {
		return ErrPasskeyFailed
	}
	user, err := s.store.User(userID)
	if err != nil {
		return err
	}
	adapted, err := asWebAuthnUser(user)
	if err != nil {
		return err
	}
	credential, err := s.wa.FinishRegistration(adapted, session, request)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPasskeyFailed, err)
	}
	encoded, err := json.Marshal(credential)
	if err != nil {
		return fmt.Errorf("encode passkey: %w", err)
	}
	passkey := store.Passkey{ID: credentialID(credential.ID), Name: name, Credential: encoded, CreatedAt: s.opts.Now().UTC()}
	_, err = s.store.UpdateUser(userID, func(u *store.User) error {
		if slices.ContainsFunc(u.Passkeys, func(p store.Passkey) bool { return p.ID == passkey.ID }) {
			return ErrPasskeyFailed
		}
		u.Passkeys = append(u.Passkeys, passkey)
		return nil
	})
	return err
}

// BeginPasskeyLogin starts a sign-in without knowing the user; the passkey
// itself says who it belongs to.
func (s *Service) BeginPasskeyLogin() (options, state []byte, err error) {
	if s.wa == nil {
		return nil, nil, ErrNoPasskeys
	}
	assertion, session, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, nil, fmt.Errorf("begin passkey login: %w", err)
	}
	return marshalPair(assertion, session)
}

// FinishPasskeyLogin verifies the assertion and returns the active user. A
// passkey with user verification counts as a complete sign-in, so no further
// factor is asked for.
func (s *Service) FinishPasskeyLogin(state []byte, request *http.Request) (store.User, error) {
	if s.wa == nil {
		return store.User{}, ErrNoPasskeys
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(state, &session); err != nil {
		return store.User{}, ErrPasskeyFailed
	}
	handler := func(_, userHandle []byte) (webauthn.User, error) {
		user, err := s.store.User(string(userHandle))
		if err != nil {
			return nil, err
		}
		return asWebAuthnUser(user)
	}
	found, credential, err := s.wa.FinishPasskeyLogin(handler, session, request)
	if err != nil {
		return store.User{}, fmt.Errorf("%w: %w", ErrPasskeyFailed, err)
	}
	owner, ok := found.(waUser)
	if !ok {
		return store.User{}, ErrPasskeyFailed
	}
	switch owner.user.Status {
	case store.StatusPending:
		return store.User{}, ErrPending
	case store.StatusDisabled:
		return store.User{}, ErrDisabled
	}
	encoded, err := json.Marshal(credential)
	if err != nil {
		return store.User{}, fmt.Errorf("encode passkey: %w", err)
	}
	id := credentialID(credential.ID)
	return s.store.UpdateUser(owner.user.ID, func(u *store.User) error {
		for index := range u.Passkeys {
			if u.Passkeys[index].ID == id {
				u.Passkeys[index].Credential = encoded // keeps the sign counter current
				u.Passkeys[index].LastUsedAt = s.opts.Now().UTC()
			}
		}
		return nil
	})
}

// DeletePasskey removes one of the user's passkeys.
func (s *Service) DeletePasskey(userID, id string) error {
	found := false
	_, err := s.store.UpdateUser(userID, func(u *store.User) error {
		before := len(u.Passkeys)
		u.Passkeys = slices.DeleteFunc(u.Passkeys, func(p store.Passkey) bool { return p.ID == id })
		found = len(u.Passkeys) != before
		return nil
	})
	if err == nil && !found {
		return ErrNoPasskeys
	}
	return err
}
