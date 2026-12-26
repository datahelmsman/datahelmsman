package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// connectionsFile is the file name of the saved-connection store inside the
// datahelmsman configuration directory.
const connectionsFile = "connections.json"

// ConfigDir returns the datahelmsman configuration directory, creating it when
// missing.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	dir := filepath.Join(base, "datahelmsman")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create config directory: %w", err)
	}
	return dir, nil
}

// Store persists saved connections as JSON in the datahelmsman configuration
// directory. It does no locking: the app only reads it, once, to import a
// legacy file.
type Store struct {
	path string
}

// NewStore returns a store at the default configuration path.
func NewStore() (*Store, error) {
	dir, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	return &Store{path: filepath.Join(dir, connectionsFile)}, nil
}

// NewStoreAt returns a store at an explicit path, which lets callers keep
// test data out of the user configuration directory.
func NewStoreAt(path string) *Store {
	return &Store{path: path}
}

// Load returns the saved connections. A missing file is an empty store.
func (s *Store) Load() ([]Connection, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read connections: %w", err)
	}
	var connections []Connection
	if err := json.Unmarshal(data, &connections); err != nil {
		return nil, fmt.Errorf("parse connections: %w", err)
	}
	return connections, nil
}

// Save persists connections atomically with owner-only permissions.
func (s *Store) Save(connections []Connection) error {
	data, err := json.MarshalIndent(connections, "", "  ")
	if err != nil {
		return fmt.Errorf("encode connections: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	temporary := s.path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return fmt.Errorf("write connections: %w", err)
	}
	if err := os.Rename(temporary, s.path); err != nil {
		if removeErr := os.Remove(temporary); removeErr != nil && !os.IsNotExist(removeErr) {
			return fmt.Errorf("replace connections: %w (cleanup: %v)", err, removeErr)
		}
		return fmt.Errorf("replace connections: %w", err)
	}
	return nil
}

// Upsert adds or replaces the connection identified by name.
func (s *Store) Upsert(connection Connection) ([]Connection, error) {
	connections, err := s.Load()
	if err != nil {
		return nil, err
	}
	replaced := false
	for index := range connections {
		if connections[index].Name == connection.Name {
			connections[index] = connection
			replaced = true
			break
		}
	}
	if !replaced {
		connections = append(connections, connection)
	}
	return connections, s.Save(connections)
}

// Delete removes the connection identified by name. It reports whether the
// connection existed.
func (s *Store) Delete(name string) (bool, error) {
	connections, err := s.Load()
	if err != nil {
		return false, err
	}
	remaining := make([]Connection, 0, len(connections))
	found := false
	for _, connection := range connections {
		if connection.Name == name {
			found = true
			continue
		}
		remaining = append(remaining, connection)
	}
	if !found {
		return false, nil
	}
	return true, s.Save(remaining)
}

// Find returns the connection identified by name.
func (s *Store) Find(name string) (Connection, bool, error) {
	connections, err := s.Load()
	if err != nil {
		return Connection{}, false, err
	}
	for _, connection := range connections {
		if connection.Name == name {
			return connection, true, nil
		}
	}
	return Connection{}, false, nil
}
