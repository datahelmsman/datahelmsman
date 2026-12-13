package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Environment variable names read by FromEnv.
const (
	envListen = "MYMONGO_LISTEN"
	envDir    = "MYMONGO_CONFIG_DIR"
	envURI    = "MYMONGO_URI"
	envDebug  = "MYMONGO_DEBUG"
	envAuth   = "MYMONGO_AUTH"
	envUser   = "MYMONGO_USER"
	envPass   = "MYMONGO_PASSWORD"
	envBase   = "MYMONGO_BASE_URL"
	envHealth = "MYMONGO_HEALTH_PATH"
	envPage   = "MYMONGO_PAGE_SIZE"
	envRO     = "MYMONGO_READ_ONLY"
	envNoDel  = "MYMONGO_NO_DELETE"
	envMaxMB  = "MYMONGO_MAX_IMPORT_MB"
)

// Authentication strategies. Authentication is off unless one is configured.
const (
	AuthNone  = "none"
	AuthBasic = "basic"
	AuthForm  = "form"
)

// Config holds runtime settings.
type Config struct {
	// Listen is the HTTP listen address.
	Listen string
	// Dir is the directory holding connections.json.
	Dir string
	// InitialURI, when set, is offered as the connection named "default".
	InitialURI string
	// Debug enables debug logging.
	Debug bool
	// Auth is one of AuthNone, AuthBasic or AuthForm.
	Auth string
	// Username and Password are the single admin credentials for basic/form.
	Username, Password string
	// BaseURL is the path prefix the app is served under; it starts and ends
	// with a slash.
	BaseURL string
	// HealthPath is the unauthenticated health-check path.
	HealthPath string
	// PageSize is the number of documents per page.
	PageSize int64
	// ReadOnly refuses every write request; NoDelete refuses only deletes.
	ReadOnly, NoDelete bool
	// MaxBodyBytes caps the size of any request body, which bounds imports.
	MaxBodyBytes int64
	// MaxPropSize is the encoded size above which a cell shows a marker
	// instead of its value.
	MaxPropSize int
}

// Validate reports unusable settings. An authentication strategy without
// credentials is rejected rather than silently running open.
func (c *Config) Validate() error {
	switch c.Auth {
	case AuthNone:
	case AuthBasic, AuthForm:
		if c.Username == "" || c.Password == "" {
			return fmt.Errorf("%s=%s requires %s and %s", envAuth, c.Auth, envUser, envPass)
		}
	default:
		return fmt.Errorf("%s must be none, basic or form, got %q", envAuth, c.Auth)
	}
	c.BaseURL = "/" + strings.Trim(c.BaseURL, "/")
	if c.BaseURL != "/" {
		c.BaseURL += "/"
	}
	if !strings.HasPrefix(c.HealthPath, "/") {
		return fmt.Errorf("%s must start with /", envHealth)
	}
	return nil
}

// FromEnv reads the configuration from the environment, applying defaults.
func FromEnv() (Config, error) {
	cfg := Config{
		Listen:       getenv(envListen, "127.0.0.1:8081"),
		InitialURI:   os.Getenv(envURI),
		Debug:        os.Getenv(envDebug) == "1",
		ReadOnly:     os.Getenv(envRO) == "1",
		NoDelete:     os.Getenv(envNoDel) == "1",
		Auth:         getenv(envAuth, AuthNone),
		Username:     os.Getenv(envUser),
		Password:     os.Getenv(envPass),
		BaseURL:      getenv(envBase, "/"),
		HealthPath:   getenv(envHealth, "/status"),
		PageSize:     10,
		MaxBodyBytes: 64 << 20,
		// Same default as mongo-express' maxPropSize.
		MaxPropSize: 100 * 1000,
	}
	if text := os.Getenv(envMaxMB); text != "" {
		megabytes, err := strconv.ParseInt(text, 10, 64)
		if err != nil || megabytes < 1 || megabytes > 4096 {
			return Config{}, fmt.Errorf("%s must be an integer between 1 and 4096", envMaxMB)
		}
		cfg.MaxBodyBytes = megabytes << 20
	}
	if text := os.Getenv(envPage); text != "" {
		size, err := strconv.ParseInt(text, 10, 64)
		if err != nil || size < 1 || size > 200 {
			return Config{}, fmt.Errorf("%s must be an integer between 1 and 200", envPage)
		}
		cfg.PageSize = size
	}
	if dir := os.Getenv(envDir); dir != "" {
		cfg.Dir = dir
	} else {
		dir, err := ConfigDir()
		if err != nil {
			return Config{}, err
		}
		cfg.Dir = dir
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// StorePath returns the path of the saved-connections file.
func (c Config) StorePath() string {
	return filepath.Join(c.Dir, connectionsFile)
}

// Connections loads saved connections and prepends the environment-provided
// "default" connection when no saved connection uses that name.
func (c Config) Connections() ([]Connection, error) {
	saved, err := NewStoreAt(c.StorePath()).Load()
	if err != nil {
		return nil, fmt.Errorf("load connections: %w", err)
	}
	if c.InitialURI == "" {
		return saved, nil
	}
	for _, connection := range saved {
		if connection.Name == "default" {
			return saved, nil
		}
	}
	return append([]Connection{{Name: "default", URI: c.InitialURI}}, saved...), nil
}

// FixedConnections names the connections that come from the environment and
// so are not editable in the UI.
func (c Config) FixedConnections(connections []Connection) []string {
	if c.InitialURI == "" {
		return nil
	}
	for _, connection := range connections {
		if connection.Name == "default" && connection.URI != c.InitialURI {
			return nil // a saved connection took the name
		}
	}
	return []string{"default"}
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
