package config

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
)

// Kind names the database engine a connection talks to.
const (
	KindMongo      = "mongo"
	KindPostgres   = "postgres"
	KindMySQL      = "mysql"
	KindMariaDB    = "mariadb"
	KindMSSQL      = "mssql"
	KindSQLite     = "sqlite"
	KindClickHouse = "clickhouse"
	KindOracle     = "oracle"
	KindFirebird   = "firebird"
	// KindLibSQL is a libSQL server (sqld, Turso): SQLite over the network.
	KindLibSQL = "libsql"
	// KindQuestDB is QuestDB over its PostgreSQL wire protocol; it needs its
	// own catalog queries.
	KindQuestDB = "questdb"
	// KindH2 is H2 in PostgreSQL server mode (-pg).
	KindH2 = "h2"
	// KindExasol is Exasol; its driver cannot be tunnelled.
	KindExasol = "exasol"
	// KindCouchbase is a self-hosted Couchbase Server (SQL++ view).
	KindCouchbase = "couchbase"
	// KindS3 and KindSFTP are file storages, browsed in their own view.
	KindS3   = "s3"
	KindSFTP = "sftp"
	// KindLocal is a folder of this machine, browsed like a storage. Only the
	// desktop editions offer it.
	KindLocal = "local"
	// KindRedis is a key-value server speaking the Redis protocol (Redis,
	// Valkey, KeyDB, Dragonfly), browsed in its own view.
	KindRedis = "redis"
	// KindCassandra is Apache Cassandra or ScyllaDB, browsed in a CQL view.
	KindCassandra = "cassandra"
)

// Kinds lists the supported kinds in the order the form offers them.
var Kinds = []string{KindMongo, KindPostgres, KindMySQL, KindMariaDB, KindMSSQL, KindClickHouse, KindOracle, KindFirebird, KindLibSQL, KindQuestDB, KindH2, KindExasol, KindSQLite, KindRedis, KindCassandra, KindCouchbase, KindS3, KindSFTP, KindLocal}

// IsSQL reports whether kind is a table-oriented engine; those get their own
// UI, separate from the document-oriented one.
func IsSQL(kind string) bool {
	return kind != KindMongo && kind != "" && !IsStorage(kind) && !IsKV(kind) && !IsCQL(kind) && !IsCB(kind)
}

// IsCQL reports whether kind is a Cassandra-compatible server (CQL view).
func IsCQL(kind string) bool { return kind == KindCassandra }

// IsCB reports whether kind is Couchbase (SQL++ view).
func IsCB(kind string) bool { return kind == KindCouchbase }

// IsKV reports whether kind is a key-value server, the fourth UI.
func IsKV(kind string) bool { return kind == KindRedis }

// IsStorage reports whether kind is file storage (S3, SFTP, folder), which has a
// third UI next to the table and the document one.
func IsStorage(kind string) bool { return kind == KindS3 || kind == KindSFTP || kind == KindLocal }

// Access levels of an agent on a connection.
const (
	AgentNone  = ""
	AgentRead  = "read"
	AgentWrite = "write"
)

// Connection is a saved database server. URI may contain credentials and must
// never be rendered; use Redacted for display.
type Connection struct {
	// ID is the stable identifier used in URLs. Names are only unique per
	// owner, so they cannot serve as identifiers.
	ID string `json:"id,omitempty"`
	// Owner is the user id of the creator; empty for the environment connection.
	Owner string `json:"owner,omitempty"`
	// Kind is the engine; empty means MongoDB (connections saved before SQL
	// support existed).
	Kind     string `json:"kind,omitempty"`
	Name     string `json:"name"`
	URI      string `json:"uri"`
	ReadOnly bool   `json:"read_only"`
	// Shared makes the connection usable by every active user.
	Shared bool `json:"shared,omitempty"`
	// Agent is what an agent may do through the MCP server: AgentNone (the
	// default), AgentRead or AgentWrite.
	Agent string `json:"agent,omitempty"`
	// SSH, when set, reaches the server through an SSH jump host. It holds
	// secrets: never render it.
	SSH *tunnel.Config `json:"ssh,omitempty"`
}

// Validate reports whether the connection fields are usable.
func (c Connection) Validate() error { return c.ValidateFor(false) }

// ValidateFor is Validate; with anySQLitePath (desktop edition) a SQLite
// location may be any non-empty file path instead of a name inside the
// SQLite directory.
func (c Connection) ValidateFor(anySQLitePath bool) error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if strings.ContainsAny(c.Name, "/?#%") {
		return errors.New("name must not contain / ? # %")
	}
	if c.Agent != AgentNone && c.Agent != AgentRead && c.Agent != AgentWrite {
		return errors.New("unknown agent access level")
	}
	if c.SSH != nil {
		if c.EffectiveKind() == KindLocal {
			return errors.New("an SSH tunnel does not apply to a local folder")
		}
		if c.EffectiveKind() == KindSQLite {
			return errors.New("an SSH tunnel does not apply to a SQLite file")
		}
		if c.EffectiveKind() == KindLibSQL {
			return errors.New("the libSQL driver cannot use an SSH tunnel")
		}
		if c.EffectiveKind() == KindExasol {
			return errors.New("the Exasol driver cannot use an SSH tunnel")
		}
		if err := c.SSH.Validate(); err != nil {
			return err
		}
	}
	if c.EffectiveKind() == KindSFTP && c.SSH == nil {
		return errors.New("sftp needs the SSH settings (host, user, password or key)")
	}
	switch c.EffectiveKind() {
	case KindLocal:
		if !filepath.IsAbs(c.URI) || strings.ContainsRune(c.URI, 0) {
			return errors.New("the folder must be given with its full path")
		}
		return nil
	case KindSFTP:
		if strings.ContainsRune(c.URI, 0) || slices.Contains(strings.Split(c.URI, "/"), "..") {
			return errors.New("start directory must not contain .. parts")
		}
		return nil
	case KindS3:
		_, err := storage.ParseS3(c.URI)
		return err
	case KindMongo:
		return validateURL(c.URI, "mongodb://, mongodb+srv://", "mongodb", "mongodb+srv")
	case KindPostgres, KindQuestDB, KindH2:
		return validateURL(c.URI, "postgres:// or postgresql://", "postgres", "postgresql")
	case KindMySQL, KindMariaDB:
		return validateURL(c.URI, "mysql:// or mariadb://", "mysql", "mariadb")
	case KindMSSQL:
		return validateURL(c.URI, "sqlserver:// or mssql://", "sqlserver", "mssql")
	case KindOracle:
		return validateURL(c.URI, "oracle://", "oracle")
	case KindFirebird:
		return validateURL(c.URI, "firebird://", "firebird")
	case KindCouchbase:
		return validateURL(c.URI, "couchbase://", "couchbase")
	case KindExasol:
		return validateURL(c.URI, "exasol://", "exasol")
	case KindLibSQL:
		return validateURL(c.URI, "libsql://", "libsql")
	case KindClickHouse:
		return validateURL(c.URI, "clickhouse://", "clickhouse")
	case KindCassandra:
		return validateURL(c.URI, "cassandra://", "cassandra")
	case KindRedis:
		return validateURL(c.URI, "redis:// or rediss://", "redis", "rediss")
	case KindSQLite:
		if anySQLitePath {
			if strings.TrimSpace(c.URI) == "" || strings.ContainsRune(c.URI, 0) {
				return errors.New("file path is required")
			}
			return nil
		}
		return validateSQLiteName(c.URI)
	}
	return fmt.Errorf("unsupported kind %q", c.Kind)
}

// EffectiveKind returns the kind with the legacy empty value resolved.
func (c Connection) EffectiveKind() string {
	if c.Kind == "" {
		return KindMongo
	}
	return c.Kind
}

func validateURL(raw, want string, schemes ...string) error {
	parsed, err := safeurl.Parse(raw)
	if err != nil {
		return fmt.Errorf("uri: %w", err)
	}
	if !slices.Contains(schemes, parsed.Scheme) {
		return fmt.Errorf("uri must start with %s", want)
	}
	if parsed.Host == "" {
		return errors.New("uri has no host")
	}
	return nil
}

// validateSQLiteName checks the cheap, syntactic part of a SQLite location:
// a plain relative file name. The directory containment is enforced again,
// with symlinks resolved, when the file is opened.
func validateSQLiteName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("file name is required")
	case strings.ContainsAny(name, "\\\x00?#:"):
		return errors.New("file name contains forbidden characters")
	case filepath.IsAbs(name) || strings.HasPrefix(name, "/"):
		return errors.New("file name must be relative to the SQLite directory")
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || part == "." || part == "" {
			return errors.New("file name must not contain empty, . or .. parts")
		}
	}
	return nil
}

// isPath reports whether the URI is a file path, not a server address.
func (c Connection) isPath() bool {
	kind := c.EffectiveKind()
	return kind == KindSQLite || kind == KindSFTP || kind == KindLocal
}

// Redacted returns the URI with the password removed, safe for display.
func (c Connection) Redacted() string {
	if c.isPath() {
		return c.URI
	}
	parsed, err := safeurl.Parse(c.URI)
	if err != nil {
		return ""
	}
	return parsed.Redacted()
}

// Hosts lists the host names or addresses the connection will dial: those of
// its URI and its SSH server. A SQLite file has none.
func (c Connection) Hosts() []string {
	var hosts []string
	if !c.isPath() {
		if parsed, err := safeurl.Parse(c.URI); err == nil {
			for _, hostport := range strings.Split(parsed.Host, ",") {
				host := hostport
				if h, _, err := net.SplitHostPort(hostport); err == nil {
					host = h
				}
				if host = strings.Trim(host, "[]"); host != "" {
					hosts = append(hosts, host)
				}
			}
		}
	}
	if c.SSH != nil && c.SSH.Host != "" {
		hosts = append(hosts, c.SSH.Host)
	}
	return hosts
}
