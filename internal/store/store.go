package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

// Role is what a user may do.
type Role string

// Status is where a user is in the approval life cycle.
type Status string

// Roles and statuses.
const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"

	StatusPending  Status = "pending"
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
)

// User is an account. PasswordHash is an encoded Argon2id hash.
type User struct {
	ID                 string    `json:"id"`
	Email              string    `json:"email"`
	PasswordHash       string    `json:"password_hash"`
	Role               Role      `json:"role"`
	Status             Status    `json:"status"`
	MustChangePassword bool      `json:"must_change_password,omitempty"`
	CreatedAt          time.Time `json:"created_at"`

	// TOTPSecret and TOTPPending are sealed (encrypted); Pending holds the
	// secret during setup until the user proves the app works.
	TOTPSecret   string `json:"totp_secret,omitempty"`
	TOTPPending  string `json:"totp_pending,omitempty"`
	TOTPEnabled  bool   `json:"totp_enabled,omitempty"`
	TOTPLastStep int64  `json:"totp_last_step,omitempty"`
	// RecoveryHashes are SHA-256 hashes of the unused recovery codes.
	RecoveryHashes []string `json:"recovery_hashes,omitempty"`

	Passkeys []Passkey `json:"passkeys,omitempty"`

	// AgentTokenHash is the SHA-256 hash of the token the user's agents sign
	// in with, made at AgentTokenAt.
	AgentTokenHash string    `json:"agent_token_hash,omitempty"`
	AgentTokenAt   time.Time `json:"agent_token_at,omitzero"`
}

// Passkey is a registered WebAuthn credential. Credential is the library's
// JSON encoding of the credential record (public key, sign counter, flags).
type Passkey struct {
	// ID is the credential id, base64url without padding.
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
	CreatedAt  time.Time       `json:"created_at"`
	LastUsedAt time.Time       `json:"last_used_at,omitempty"`
}

// IsAdmin reports whether the user is an active admin.
func (u User) IsAdmin() bool { return u.Role == RoleAdmin && u.Status == StatusActive }

// Errors reported by the store.
var (
	ErrEmailTaken   = errors.New("email already registered")
	ErrUserNotFound = errors.New("user not found")
	ErrLastAdmin    = errors.New("this would leave no active admin")
)

var (
	usersBucket  = []byte("users")
	emailsBucket = []byte("emails") // lower-case email -> user id
	connsBucket  = []byte("connections")
)

// Store is the embedded database.
type Store struct{ db *bolt.DB }

// ErrLocked reports a database another process has open.
var ErrLocked = errors.New("DataHelmsman is already running with this configuration")

// Open opens (creating if needed) the database file with owner-only
// permissions.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		if errors.Is(err, bolterrors.ErrTimeout) {
			return nil, fmt.Errorf("%w (%s)", ErrLocked, path)
		}
		return nil, fmt.Errorf("open database %q: %w", path, err)
	}
	// The file is created 0600, but one that already existed keeps its mode.
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			slog.Warn("database file is readable by others and could not be restricted", "path", path, "error", err)
		}
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{usersBucket, emailsBucket, connsBucket, scriptsBucket} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("prepare database: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func newID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic(err) // crypto/rand failing is unrecoverable
	}
	return hex.EncodeToString(buffer)
}

func key(email string) []byte { return []byte(strings.ToLower(email)) }

func read(tx *bolt.Tx, id string) (User, error) {
	data := tx.Bucket(usersBucket).Get([]byte(id))
	if data == nil {
		return User{}, ErrUserNotFound
	}
	var user User
	if err := json.Unmarshal(data, &user); err != nil {
		return User{}, fmt.Errorf("decode user %s: %w", id, err)
	}
	return user, nil
}

func write(tx *bolt.Tx, user User) error {
	data, err := json.Marshal(user)
	if err != nil {
		return fmt.Errorf("encode user: %w", err)
	}
	return tx.Bucket(usersBucket).Put([]byte(user.ID), data)
}

func all(tx *bolt.Tx) ([]User, error) {
	var users []User
	err := tx.Bucket(usersBucket).ForEach(func(_, data []byte) error {
		var user User
		if err := json.Unmarshal(data, &user); err != nil {
			return fmt.Errorf("decode user: %w", err)
		}
		users = append(users, user)
		return nil
	})
	sort.Slice(users, func(i, j int) bool { return users[i].CreatedAt.Before(users[j].CreatedAt) })
	return users, err
}

func hasActiveAdmin(users []User) bool {
	for _, user := range users {
		if user.IsAdmin() {
			return true
		}
	}
	return false
}

// CreateUser registers a user. When no active admin exists yet, the user
// becomes an active admin; otherwise the user is pending until approved. The
// decision and the insert share one transaction, so two simultaneous first
// registrations cannot both become admin.
func (s *Store) CreateUser(user User) (User, error) {
	err := s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(emailsBucket).Get(key(user.Email)) != nil {
			return ErrEmailTaken
		}
		users, err := all(tx)
		if err != nil {
			return err
		}
		user.ID = newID()
		user.Role, user.Status = RoleUser, StatusPending
		if !hasActiveAdmin(users) {
			user.Role, user.Status = RoleAdmin, StatusActive
		}
		if err := tx.Bucket(emailsBucket).Put(key(user.Email), []byte(user.ID)); err != nil {
			return err
		}
		return write(tx, user)
	})
	return user, err
}

// User returns a user by id.
func (s *Store) User(id string) (User, error) {
	var user User
	err := s.db.View(func(tx *bolt.Tx) (err error) { user, err = read(tx, id); return })
	return user, err
}

// UserByEmail returns a user by email, case-insensitively.
func (s *Store) UserByEmail(email string) (User, error) {
	var user User
	err := s.db.View(func(tx *bolt.Tx) error {
		id := tx.Bucket(emailsBucket).Get(key(email))
		if id == nil {
			return ErrUserNotFound
		}
		var err error
		user, err = read(tx, string(id))
		return err
	})
	return user, err
}

// Users lists all users, oldest first.
func (s *Store) Users() ([]User, error) {
	var users []User
	err := s.db.View(func(tx *bolt.Tx) (err error) { users, err = all(tx); return })
	return users, err
}

// UpdateUser applies fn to the stored user. The email is immutable. A change
// that would leave the system without an active admin is refused.
func (s *Store) UpdateUser(id string, fn func(*User) error) (User, error) {
	var updated User
	err := s.db.Update(func(tx *bolt.Tx) error {
		user, err := read(tx, id)
		if err != nil {
			return err
		}
		before, err := all(tx)
		if err != nil {
			return err
		}
		email := user.Email
		if err := fn(&user); err != nil {
			return err
		}
		user.ID, user.Email = id, email
		if err := write(tx, user); err != nil {
			return err
		}
		after, err := all(tx)
		if err != nil {
			return err
		}
		if hasActiveAdmin(before) && !hasActiveAdmin(after) {
			return ErrLastAdmin
		}
		updated = user
		return nil
	})
	return updated, err
}

// DeleteUser removes a user, refusing to remove the last active admin.
func (s *Store) DeleteUser(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		user, err := read(tx, id)
		if err != nil {
			return err
		}
		before, err := all(tx)
		if err != nil {
			return err
		}
		if err := tx.Bucket(usersBucket).Delete([]byte(id)); err != nil {
			return err
		}
		if err := tx.Bucket(emailsBucket).Delete(key(user.Email)); err != nil {
			return err
		}
		if err := dropScripts(tx, "", id); err != nil {
			return err
		}
		after, err := all(tx)
		if err != nil {
			return err
		}
		if hasActiveAdmin(before) && !hasActiveAdmin(after) {
			return ErrLastAdmin
		}
		return nil
	})
}

// Connection is a saved database server. URI holds the sealed (encrypted)
// connection string; the store never sees the clear text.
type Connection struct {
	ID       string `json:"id"`
	Owner    string `json:"owner"`
	Kind     string `json:"kind,omitempty"`
	Name     string `json:"name"`
	URI      string `json:"uri"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Shared   bool   `json:"shared,omitempty"`
	Agent    string `json:"agent,omitempty"`
	// SSH is the sealed JSON of the SSH tunnel settings; empty without one.
	SSH       string    `json:"ssh,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// NewConnectionID returns a fresh id for a connection.
func NewConnectionID() string { return newID() }

// PutConnection inserts or replaces a connection.
func (s *Store) PutConnection(c Connection) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		data, err := json.Marshal(c)
		if err != nil {
			return fmt.Errorf("encode connection: %w", err)
		}
		return tx.Bucket(connsBucket).Put([]byte(c.ID), data)
	})
}

// DeleteConnection removes a connection; a missing one is not an error.
func (s *Store) DeleteConnection(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := dropScripts(tx, id, ""); err != nil {
			return err
		}
		return tx.Bucket(connsBucket).Delete([]byte(id))
	})
}

// Connections lists all saved connections, oldest first.
func (s *Store) Connections() ([]Connection, error) {
	var list []Connection
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(connsBucket).ForEach(func(_, data []byte) error {
			var c Connection
			if err := json.Unmarshal(data, &c); err != nil {
				return fmt.Errorf("decode connection: %w", err)
			}
			list = append(list, c)
			return nil
		})
	})
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	return list, err
}
