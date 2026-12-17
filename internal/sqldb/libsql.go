package sqldb

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/tursodatabase/libsql-client-go/libsql" // pure Go driver for sqld / Turso

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

// libsqlParse validates libsql://[:authToken@]host[:port][?tls=false] and
// returns what the driver needs. libSQL (sqld, Turso) is SQLite over the
// network: it uses the SQLite dialect. The driver has no hook for dialing, so
// an SSH tunnel cannot be used; tls=false (plain HTTP) is for servers on a
// trusted network or a local sqld.
func libsqlParse(uri string) (target, token string, tls bool, err error) {
	parsed, err := safeurl.Parse(uri)
	if err != nil {
		return "", "", false, fmt.Errorf("libsql uri: %w", err)
	}
	if parsed.Scheme != "libsql" {
		return "", "", false, fmt.Errorf("libsql uri must start with libsql://")
	}
	if parsed.Hostname() == "" {
		return "", "", false, fmt.Errorf("libsql uri needs a host")
	}
	tls = true
	for key, values := range parsed.Query() {
		if key != "tls" {
			return "", "", false, fmt.Errorf("libsql uri: option %q is not allowed", key)
		}
		tls = strings.ToLower(values[len(values)-1]) != "false"
	}
	token, _ = parsed.User.Password()
	return "libsql://" + parsed.Host, token, tls, nil
}

func openLibSQL(uri string) (*sql.DB, error) {
	target, token, tls, err := libsqlParse(uri)
	if err != nil {
		return nil, err
	}
	options := []libsql.Option{libsql.WithTls(tls)}
	if token != "" {
		options = append(options, libsql.WithAuthToken(token))
	}
	connector, err := libsql.NewConnector(target, options...)
	if err != nil {
		return nil, fmt.Errorf("open libsql: %w", err)
	}
	return sql.OpenDB(connector), nil
}
