package sqldb

import (
	"fmt"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

// pgxParse validates the user supplied URI and returns the connection string
// for the driver. Only the URL form is accepted so that keyword/value strings
// cannot smuggle in options such as sslrootcert or service files; read-only
// connections additionally start every session in read-only mode.
func pgxParse(uri string, readOnly bool) (string, error) {
	parsed, err := safeurl.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("postgres uri: %w", err)
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return "", fmt.Errorf("postgres uri must start with postgres:// or postgresql://")
	}
	query := parsed.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "sslmode", "connect_timeout", "application_name", "search_path", "target_session_attrs":
		default:
			return "", fmt.Errorf("postgres uri: option %q is not allowed", key)
		}
	}
	if query.Get("connect_timeout") == "" {
		query.Set("connect_timeout", "10")
	}
	if query.Get("application_name") == "" {
		query.Set("application_name", "datahelmsman")
	}
	if readOnly {
		query.Set("default_transaction_read_only", "on")
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
