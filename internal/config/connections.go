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
	Name     string `json:"name"`
	URI      string `json:"uri"`
	ReadOnly bool   `json:"read_only"`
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
