package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Limits keep one user from filling the database.
const (
	// MaxScriptBytes is the largest script or history entry.
	MaxScriptBytes = 100 << 10
	// MaxScriptName is the longest script name in bytes.
	MaxScriptName = 100
	// MaxSavedScripts is how many named scripts one user keeps per connection.
	MaxSavedScripts = 200
	// MaxHistory is how many console runs are remembered per user and connection.
	MaxHistory = 50
)

// ErrScriptInvalid reports a script the store refuses; the message is for the user.
var ErrScriptInvalid = errors.New("invalid script")

// ErrScriptNotFound reports an unknown script id.
var ErrScriptNotFound = errors.New("script not found")

var scriptsBucket = []byte("scripts")

// Script is a console script: a named one the user saved, or a history entry.
type Script struct {
	ID   string    `json:"id"`
	Name string    `json:"name,omitempty"`
	SQL  string    `json:"sql"`
	At   time.Time `json:"at"`
}

// Keys are kind NUL connection NUL user NUL id, so all scripts of a user and
// connection share a prefix and a connection's scripts can be dropped at once.
const (
	kindHistory = "h"
	kindSaved   = "s"
	sep         = "\x00"
)

func scriptPrefix(kind, conn, user string) []byte {
	return []byte(kind + sep + conn + sep + user + sep)
}

func scriptsOf(tx *bolt.Tx, kind, conn, user string) ([]Script, error) {
	var list []Script
	cursor := tx.Bucket(scriptsBucket).Cursor()
	prefix := scriptPrefix(kind, conn, user)
	for k, v := cursor.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = cursor.Next() {
		var script Script
		if err := json.Unmarshal(v, &script); err != nil {
			return nil, fmt.Errorf("decode script: %w", err)
		}
		list = append(list, script)
	}
	return list, nil
}

func checkScript(sql string) error {
	switch {
	case strings.TrimSpace(sql) == "":
		return fmt.Errorf("%w: the script is empty", ErrScriptInvalid)
	case len(sql) > MaxScriptBytes:
		return fmt.Errorf("%w: scripts are limited to %d KB", ErrScriptInvalid, MaxScriptBytes>>10)
	}
	return nil
}

// AddHistory remembers a console run. Running the same text again moves it to
// the top instead of adding a copy; only the newest MaxHistory entries stay.
// Texts too large for the store are skipped silently.
func (s *Store) AddHistory(user, conn, sql string) error {
	if checkScript(sql) != nil {
		return nil
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(scriptsBucket)
		existing, err := scriptsOf(tx, kindHistory, conn, user)
		if err != nil {
			return err
		}
		prefix := scriptPrefix(kindHistory, conn, user)
		for _, old := range existing {
			if old.SQL == sql {
				if err := bucket.Delete(append(bytes.Clone(prefix), old.ID...)); err != nil {
					return err
				}
			}
		}
		now := time.Now().UTC()
		// The id sorts by time, so the key order is the run order.
		id := fmt.Sprintf("%020d-%s", now.UnixNano(), newID()[:6])
		data, err := json.Marshal(Script{ID: id, SQL: sql, At: now})
		if err != nil {
			return err
		}
		if err := bucket.Put(append(bytes.Clone(prefix), id...), data); err != nil {
			return err
		}
		existing, err = scriptsOf(tx, kindHistory, conn, user)
		if err != nil {
			return err
		}
		for len(existing) > MaxHistory {
			if err := bucket.Delete(append(bytes.Clone(prefix), existing[0].ID...)); err != nil {
				return err
			}
			existing = existing[1:]
		}
		return nil
	})
}

// History lists the remembered runs, newest first.
func (s *Store) History(user, conn string) ([]Script, error) {
	var list []Script
	err := s.db.View(func(tx *bolt.Tx) (err error) {
		list, err = scriptsOf(tx, kindHistory, conn, user)
		return err
	})
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, err
}

// ClearHistory forgets the user's runs on a connection.
func (s *Store) ClearHistory(user, conn string) error {
	return s.deletePrefix(scriptPrefix(kindHistory, conn, user))
}

// SaveScript stores a named script and returns it. A script with the same
// name replaces the old one, so saving again is how you update.
func (s *Store) SaveScript(user, conn, name, sql string) (Script, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return Script{}, fmt.Errorf("%w: give the script a name", ErrScriptInvalid)
	case len(name) > MaxScriptName:
		return Script{}, fmt.Errorf("%w: names are limited to %d characters", ErrScriptInvalid, MaxScriptName)
	}
	if err := checkScript(sql); err != nil {
		return Script{}, err
	}
	var saved Script
	err := s.db.Update(func(tx *bolt.Tx) error {
		existing, err := scriptsOf(tx, kindSaved, conn, user)
		if err != nil {
			return err
		}
		prefix := scriptPrefix(kindSaved, conn, user)
		saved = Script{ID: newID(), Name: name, SQL: sql, At: time.Now().UTC()}
		for _, old := range existing {
			if old.Name == name {
				saved.ID = old.ID
			}
		}
		if saved.ID != "" && len(existing) >= MaxSavedScripts {
			replacing := false
			for _, old := range existing {
				replacing = replacing || old.ID == saved.ID
			}
			if !replacing {
				return fmt.Errorf("%w: at most %d saved scripts per connection", ErrScriptInvalid, MaxSavedScripts)
			}
		}
		data, err := json.Marshal(saved)
		if err != nil {
			return err
		}
		return tx.Bucket(scriptsBucket).Put(append(prefix, saved.ID...), data)
	})
	return saved, err
}

// Scripts lists the saved scripts by name.
func (s *Store) Scripts(user, conn string) ([]Script, error) {
	var list []Script
	err := s.db.View(func(tx *bolt.Tx) (err error) {
		list, err = scriptsOf(tx, kindSaved, conn, user)
		return err
	})
	sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	return list, err
}

// Script returns one saved script or history entry of the user.
func (s *Store) Script(user, conn, id string) (Script, error) {
	var found Script
	err := s.db.View(func(tx *bolt.Tx) error {
		for _, kind := range []string{kindSaved, kindHistory} {
			data := tx.Bucket(scriptsBucket).Get(append(scriptPrefix(kind, conn, user), id...))
			if data != nil {
				return json.Unmarshal(data, &found)
			}
		}
		return ErrScriptNotFound
	})
	return found, err
}

// DeleteScript removes a saved script; an unknown id is not an error.
func (s *Store) DeleteScript(user, conn, id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(scriptsBucket).Delete(append(scriptPrefix(kindSaved, conn, user), id...))
	})
}

func (s *Store) deletePrefix(prefix []byte) error {
	return s.db.Update(func(tx *bolt.Tx) error { return deletePrefixTx(tx, prefix) })
}

func deletePrefixTx(tx *bolt.Tx, prefix []byte) error {
	bucket := tx.Bucket(scriptsBucket)
	var keys [][]byte
	cursor := bucket.Cursor()
	for k, _ := cursor.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = cursor.Next() {
		keys = append(keys, bytes.Clone(k))
	}
	for _, k := range keys {
		if err := bucket.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

// dropScripts removes every script that matches: of a connection (user == "")
// or of a user (conn == "").
func dropScripts(tx *bolt.Tx, conn, user string) error {
	bucket := tx.Bucket(scriptsBucket)
	var keys [][]byte
	err := bucket.ForEach(func(k, _ []byte) error {
		parts := strings.SplitN(string(k), sep, 4)
		if len(parts) == 4 && ((conn != "" && parts[1] == conn) || (user != "" && parts[2] == user)) {
			keys = append(keys, bytes.Clone(k))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := bucket.Delete(k); err != nil {
			return err
		}
	}
	return nil
}
