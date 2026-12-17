package sqldb

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

var mssqlInstance = regexp.MustCompile(`^/[A-Za-z0-9_$#-]{1,64}$`)

// mssqlParse validates the user supplied URI and returns the connection
// string for the driver. The driver reads many options (certificate files,
// Kerberos settings, custom dialers); only the few that are needed to reach a
// server are accepted.
func mssqlParse(uri string) (string, error) {
	parsed, err := safeurl.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("sqlserver uri: %w", err)
	}
	if parsed.Scheme != "sqlserver" && parsed.Scheme != "mssql" {
		return "", fmt.Errorf("sqlserver uri must start with sqlserver:// or mssql://")
	}
	if parsed.Hostname() == "" {
		return "", fmt.Errorf("sqlserver uri needs a host")
	}
	if parsed.Path != "" && !mssqlInstance.MatchString(parsed.Path) {
		return "", fmt.Errorf("sqlserver uri: the path may only name an instance; use ?database=name for the database")
	}
	query := parsed.Query()
	clean := url.Values{}
	for key, values := range query {
		value := values[len(values)-1]
		switch strings.ToLower(strings.ReplaceAll(key, "+", " ")) {
		case "database":
			clean.Set("database", value)
		case "encrypt":
			switch strings.ToLower(value) {
			case "true", "false", "disable", "strict":
				clean.Set("encrypt", strings.ToLower(value))
			default:
				return "", fmt.Errorf("sqlserver uri: encrypt must be true, false, disable or strict")
			}
		case "trustservercertificate":
			if value != "true" && value != "false" {
				return "", fmt.Errorf("sqlserver uri: TrustServerCertificate must be true or false")
			}
			clean.Set("TrustServerCertificate", value)
		case "connection timeout":
			clean.Set("connection timeout", value)
		default:
			return "", fmt.Errorf("sqlserver uri: option %q is not allowed", key)
		}
	}
	if clean.Get("connection timeout") == "" {
		clean.Set("connection timeout", "10")
	}
	clean.Set("app name", "datahelmsman")
	parsed.Scheme = "sqlserver"
	parsed.RawQuery = clean.Encode()
	return parsed.String(), nil
}
