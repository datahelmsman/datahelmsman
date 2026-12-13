package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/datahelmsman/datahelmsman/internal/store"
)

// Errors of the second factor.
var (
	ErrInvalidCode  = errors.New("that code is not valid")
	ErrNoSecretBox  = errors.New("two-factor authentication is not available")
	ErrNoSetup      = errors.New("start the setup again")
	ErrAlreadyOn    = errors.New("two-factor authentication is already on")
	ErrNotEnabled   = errors.New("two-factor authentication is not on")
	totpIssuer      = "go-mymongo-admin"
	totpOptions     = totp.ValidateOpts{Period: 30, Skew: 1, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
	recoveryAlpha   = "abcdefghjkmnpqrstuvwxyz23456789"
	recoveryCount   = 10
	recoveryGroups  = 3
	recoveryGroupSz = 4
)

func (s *Service) seal(user store.User, purpose, plain string) (string, error) {
	if s.opts.Box == nil {
		return "", ErrNoSecretBox
	}
	return s.opts.Box.Seal(plain, user.ID+":"+purpose)
}

func (s *Service) open(user store.User, purpose, sealed string) (string, error) {
	if s.opts.Box == nil {
		return "", ErrNoSecretBox
	}
	return s.opts.Box.Open(sealed, user.ID+":"+purpose)
}

// BeginTOTP creates a new secret for the user and returns it with the
// otpauth URI for authenticator apps. It only becomes active after
// EnableTOTP proves that the app produces valid codes.
func (s *Service) BeginTOTP(userID string) (secretText, uri string, err error) {
	user, err := s.store.User(userID)
	if err != nil {
		return "", "", err
	}
	if user.TOTPEnabled {
		return "", "", ErrAlreadyOn
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: totpIssuer, AccountName: user.Email, Algorithm: otp.AlgorithmSHA1, Digits: otp.DigitsSix, Period: 30})
	if err != nil {
		return "", "", fmt.Errorf("generate secret: %w", err)
	}
	sealed, err := s.seal(user, "totp-pending", key.Secret())
	if err != nil {
		return "", "", err
	}
	if _, err := s.store.UpdateUser(userID, func(u *store.User) error { u.TOTPPending = sealed; return nil }); err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

func normalizeCode(code string) string {
	return strings.NewReplacer(" ", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(code)))
}

// matchTOTP finds the time step in which code is valid, allowing one step of
// clock drift. It returns -1 when no step matches.
func (s *Service) matchTOTP(secretText, code string) int64 {
	now := s.opts.Now().Unix() / int64(totpOptions.Period)
	for _, skew := range []int64{0, -1, 1} {
		step := now + skew
		want, err := totp.GenerateCodeCustom(secretText, time.Unix(step*int64(totpOptions.Period), 0), totpOptions)
		if err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return step
		}
	}
	return -1
}

func newRecoveryCodes() (display, hashes []string, err error) {
	for range recoveryCount {
		var groups []string
		for range recoveryGroups {
			group := make([]byte, recoveryGroupSz)
			for i := range group {
				n, err := rand.Int(rand.Reader, big.NewInt(int64(len(recoveryAlpha))))
				if err != nil {
					return nil, nil, fmt.Errorf("read randomness: %w", err)
				}
				group[i] = recoveryAlpha[n.Int64()]
			}
			groups = append(groups, string(group))
		}
		code := strings.Join(groups, "-")
		display = append(display, code)
		hashes = append(hashes, hashRecovery(code))
	}
	return display, hashes, nil
}

func hashRecovery(code string) string {
	sum := sha256.Sum256([]byte(normalizeCode(code)))
	return hex.EncodeToString(sum[:])
}

// EnableTOTP turns two-factor authentication on after the user entered a
// valid code for the pending secret. It returns the recovery codes, which
// are shown once.
func (s *Service) EnableTOTP(userID, code string) ([]string, error) {
	user, err := s.store.User(userID)
	if err != nil {
		return nil, err
	}
	if user.TOTPPending == "" {
		return nil, ErrNoSetup
	}
	secretText, err := s.open(user, "totp-pending", user.TOTPPending)
	if err != nil {
		return nil, err
	}
	step := s.matchTOTP(secretText, normalizeCode(code))
	if step < 0 {
		return nil, ErrInvalidCode
	}
	sealed, err := s.seal(user, "totp", secretText)
	if err != nil {
		return nil, err
	}
	display, hashes, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateUser(userID, func(u *store.User) error {
		u.TOTPSecret, u.TOTPPending, u.TOTPEnabled, u.TOTPLastStep, u.RecoveryHashes = sealed, "", true, step, hashes
		return nil
	})
	return display, err
}

func (s *Service) checkPassword(userID, password string) error {
	user, err := s.store.User(userID)
	if err != nil {
		return err
	}
	if ok, err := verifyPassword(password, user.PasswordHash); err != nil || !ok {
		return ErrInvalidCredentials
	}
	return nil
}

// DisableTOTP turns two-factor authentication off; it asks for the password
// so a stolen session cannot remove the protection.
func (s *Service) DisableTOTP(userID, password string) error {
	if err := s.checkPassword(userID, password); err != nil {
		return err
	}
	_, err := s.store.UpdateUser(userID, clearTOTP)
	return err
}

func clearTOTP(u *store.User) error {
	u.TOTPSecret, u.TOTPPending, u.TOTPEnabled, u.TOTPLastStep, u.RecoveryHashes = "", "", false, 0, nil
	return nil
}

// RegenerateRecoveryCodes replaces all recovery codes.
func (s *Service) RegenerateRecoveryCodes(userID, password string) ([]string, error) {
	if err := s.checkPassword(userID, password); err != nil {
		return nil, err
	}
	user, err := s.store.User(userID)
	if err != nil {
		return nil, err
	}
	if !user.TOTPEnabled {
		return nil, ErrNotEnabled
	}
	display, hashes, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateUser(userID, func(u *store.User) error { u.RecoveryHashes = hashes; return nil })
	return display, err
}

// VerifySecondFactor accepts a current TOTP code or an unused recovery code.
// A TOTP code works once; a recovery code is used up. The check and the
// bookkeeping happen in one transaction, so a code cannot be replayed by a
// parallel request.
func (s *Service) VerifySecondFactor(userID, code string) error {
	code = normalizeCode(code)
	if code == "" {
		return ErrInvalidCode
	}
	user, err := s.store.User(userID)
	if err != nil {
		return err
	}
	if !user.TOTPEnabled {
		return ErrNotEnabled
	}
	secretText, err := s.open(user, "totp", user.TOTPSecret)
	if err != nil {
		return err
	}
	_, err = s.store.UpdateUser(userID, func(u *store.User) error {
		if step := s.matchTOTP(secretText, code); step > u.TOTPLastStep {
			u.TOTPLastStep = step
			return nil
		}
		hash := hashRecovery(code)
		for index, have := range u.RecoveryHashes {
			if subtle.ConstantTimeCompare([]byte(have), []byte(hash)) == 1 {
				u.RecoveryHashes = append(u.RecoveryHashes[:index:index], u.RecoveryHashes[index+1:]...)
				return nil
			}
		}
		return ErrInvalidCode
	})
	return err
}

// RecoveryCodesLeft counts the unused recovery codes.
func RecoveryCodesLeft(u store.User) int { return len(u.RecoveryHashes) }

// ResetSecondFactor lets an admin remove a user's authenticator app, recovery
// codes and passkeys, for example after a lost phone with no codes left.
func (s *Service) ResetSecondFactor(actor store.User, id string) error {
	return s.change(actor, id, func(u *store.User) error {
		u.Passkeys = nil
		return clearTOTP(u)
	})
}
