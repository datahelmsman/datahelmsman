package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Connection is a saved MongoDB server. URI may contain credentials and must
// never be rendered; use Redacted for display.
type Connection struct {
	// ID is the stable identifier used in URLs. Names are only unique per
	// owner, so they cannot serve as identifiers.
	ID string `json:"id,omitempty"`
	// Owner is the user id of the creator; empty for the environment connection.
	Owner    string `json:"owner,omitempty"`
	Name     string `json:"name"`
	URI      string `json:"uri"`
	ReadOnly bool   `json:"read_only"`
	// Shared makes the connection usable by every active user.
	Shared bool `json:"shared,omitempty"`
}

// Validate reports whether the connection fields are usable.
func (c Connection) Validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if strings.ContainsAny(c.Name, "/?#%") {
		return errors.New("name must not contain / ? # %")
	}
	parsed, err := url.Parse(c.URI)
	if err != nil {
		return fmt.Errorf("uri: %w", err)
	}
	if parsed.Scheme != "mongodb" && parsed.Scheme != "mongodb+srv" {
		return errors.New("uri must start with mongodb:// or mongodb+srv://")
	}
	if parsed.Host == "" {
		return errors.New("uri has no host")
	}
	return nil
}

// Redacted returns the URI with the password removed, safe for display.
func (c Connection) Redacted() string {
	parsed, err := url.Parse(c.URI)
	if err != nil {
		return ""
	}
	return parsed.Redacted()
}
