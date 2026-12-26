package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/store"
)

// agentTokenPrefix makes the token recognisable, also to secret scanners.
const agentTokenPrefix = "dhm_"

// ErrBadAgentToken reports a token that admits nobody.
var ErrBadAgentToken = errors.New("invalid agent token")

func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewAgentToken gives the user a token their agents sign in with, after their
// password was checked. It replaces an earlier one and is returned only once.
func (s *Service) NewAgentToken(id, password string) (string, error) {
	user, err := s.store.User(id)
	if err != nil {
		return "", err
	}
	if ok, err := verifyPassword(password, user.PasswordHash); err != nil || !ok {
		return "", ErrInvalidCredentials
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("read randomness: %w", err)
	}
	token := agentTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	_, err = s.store.UpdateUser(id, func(u *store.User) error {
		u.AgentTokenHash, u.AgentTokenAt = hashAgentToken(token), time.Now().UTC()
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// RevokeAgentToken removes the user's token.
func (s *Service) RevokeAgentToken(id string) error {
	_, err := s.store.UpdateUser(id, func(u *store.User) error {
		u.AgentTokenHash, u.AgentTokenAt = "", time.Time{}
		return nil
	})
	return err
}

// AgentUser returns the active user a token belongs to.
func (s *Service) AgentUser(token string) (store.User, error) {
	if !strings.HasPrefix(token, agentTokenPrefix) {
		return store.User{}, ErrBadAgentToken
	}
	users, err := s.store.Users()
	if err != nil {
		return store.User{}, err
	}
	hash := []byte(hashAgentToken(token))
	for _, user := range users {
		if subtle.ConstantTimeCompare(hash, []byte(user.AgentTokenHash)) == 1 &&
			user.Status == store.StatusActive && !user.MustChangePassword {
			return user, nil
		}
	}
	return store.User{}, ErrBadAgentToken
}
