package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Environment variable names read by FromEnv.
const (
	envListen = "DATAHELMSMAN_LISTEN"
	envDir    = "DATAHELMSMAN_CONFIG_DIR"
	envURI    = "DATAHELMSMAN_URI"
	envDebug  = "DATAHELMSMAN_DEBUG"
	envReg    = "DATAHELMSMAN_ALLOW_REGISTRATION"
	envKey    = "DATAHELMSMAN_SECRET_KEY"
	envPublic = "DATAHELMSMAN_PUBLIC_URL"
	envBase   = "DATAHELMSMAN_BASE_URL"
	envHealth = "DATAHELMSMAN_HEALTH_PATH"
	envProxy  = "DATAHELMSMAN_TRUSTED_PROXY"
	envPriv   = "DATAHELMSMAN_ALLOW_PRIVATE"
	envPage   = "DATAHELMSMAN_PAGE_SIZE"
	envRO     = "DATAHELMSMAN_READ_ONLY"
	envNoDel  = "DATAHELMSMAN_NO_DELETE"
	envMaxMB  = "DATAHELMSMAN_MAX_IMPORT_MB"
	envSQLite = "DATAHELMSMAN_SQLITE_DIR"
)

// Config holds runtime settings.
type Config struct {
	// Listen is the HTTP listen address.
	Listen string
	// Dir is the directory holding connections.json.
	Dir string
	// InitialURI, when set, is offered as the connection named "default".
	InitialURI string
	// SQLiteDir is the only directory SQLite connections may use. Empty
	// disables SQLite connections.
	SQLiteDir string
	// Debug enables debug logging.
	Debug bool
	// AllowRegistration lets visitors create accounts that an admin approves.
	// The first account (the admin) can always be created.
	AllowRegistration bool
	// SecretKey encrypts saved connection URIs (hex or base64, 32 bytes).
	// Empty means a key file in Dir, created on first start.
	SecretKey string
	// PublicURL is the address users type into the browser, for example
	// https://mongo.example.org. Passkeys need it; https also marks the
	// session cookie Secure behind a TLS-terminating proxy.
	PublicURL string
	// BaseURL is the path prefix the app is served under; it starts and ends
	// with a slash.
	BaseURL string
	// AllowPrivate lets connections reach loopback and private networks, which
	// a multi-user server refuses by default.
	AllowPrivate bool
	// TrustedProxy: rate limits use the last X-Forwarded-For entry.
	TrustedProxy bool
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

var healthPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

// Validate reports unusable settings and normalises the base URL.
func (c *Config) Validate() error {
	if c.PublicURL != "" {
		if _, _, err := c.WebAuthn(); err != nil {
			return err
		}
	}
	c.BaseURL = "/" + strings.Trim(c.BaseURL, "/")
	if c.BaseURL != "/" {
		c.BaseURL += "/"
	}
	for _, reserved := range []string{"/static", "/login", "/register", "/desktop", "/c/", "/tasks", "/connections", "/admin"} {
		if c.HealthPath == reserved || strings.HasPrefix(c.HealthPath, reserved+"/") || (strings.HasSuffix(reserved, "/") && strings.HasPrefix(c.HealthPath, reserved)) {
			return fmt.Errorf("%s collides with the application's own path %s", envHealth, reserved)
		}
	}
	if !healthPath.MatchString(c.HealthPath) {
		return fmt.Errorf("%s must be a plain path such as /status (letters, digits, . _ - /)", envHealth)
	}
	return nil
}

// FromEnv reads the configuration from the environment, applying defaults.
func FromEnv() (Config, error) {
	cfg := Config{
		Listen:            getenv(envListen, "127.0.0.1:8081"),
		InitialURI:        os.Getenv(envURI),
		Debug:             os.Getenv(envDebug) == "1",
		ReadOnly:          os.Getenv(envRO) == "1",
		NoDelete:          os.Getenv(envNoDel) == "1",
		AllowRegistration: os.Getenv(envReg) == "1",
		SecretKey:         os.Getenv(envKey),
		SQLiteDir:         os.Getenv(envSQLite),
		PublicURL:         strings.TrimRight(os.Getenv(envPublic), "/"),
		BaseURL:           getenv(envBase, "/"),
		HealthPath:        getenv(envHealth, "/status"),
		TrustedProxy:      os.Getenv(envProxy) == "1",
		AllowPrivate:      os.Getenv(envPriv) == "1",
		PageSize:          10,
		MaxBodyBytes:      64 << 20,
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

// LegacyPath is the connections.json of earlier versions, which is imported
// once into the database.
func (c Config) LegacyPath() string {
	return filepath.Join(c.Dir, connectionsFile)
}

// KeyPath is the file holding the encryption key when none is configured.
func (c Config) KeyPath() string {
	return filepath.Join(c.Dir, "secret.key")
}

// EnvConnections returns the connection offered by DATAHELMSMAN_URI, if any. It is
// shared with every user and cannot be edited in the UI.
func (c Config) EnvConnections() []Connection {
	if c.InitialURI == "" {
		return nil
	}
	return []Connection{{ID: "default", Name: "default", URI: c.InitialURI, Shared: true}}
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// DatabasePath is the file of the embedded user database.
func (c Config) DatabasePath() string {
	return filepath.Join(c.Dir, "datahelmsman.db")
}

// WebAuthn derives the passkey relying-party id (the host name) and the
// accepted origin from PublicURL. Without PublicURL passkeys are off.
func (c Config) WebAuthn() (rpID, origin string, err error) {
	if c.PublicURL == "" {
		return "", "", nil
	}
	parsed, err := url.Parse(c.PublicURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.Path != "" {
		return "", "", fmt.Errorf("%s must look like https://host[:port] without a path", envPublic)
	}
	return parsed.Hostname(), parsed.Scheme + "://" + parsed.Host, nil
}

// SecureCookies reports whether the public address uses https.
func (c Config) SecureCookies() bool { return strings.HasPrefix(c.PublicURL, "https://") }
