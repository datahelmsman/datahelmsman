package sqldb

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

// mysqlParse validates the user supplied URI and returns the driver
// configuration. Only a small set of options is accepted: the driver offers
// options (allowAllFiles, allowLoadLocalInfile, multiStatements, custom TLS
// names, unix sockets) that would widen what a console user can reach, and
// they are never switched on.
func mysqlParse(uri string, readOnly, maria bool) (*mysql.Config, error) {
	parsed, err := safeurl.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("mysql uri: %w", err)
	}
	if parsed.Scheme != "mysql" && parsed.Scheme != "mariadb" {
		return nil, fmt.Errorf("mysql uri must start with mysql:// or mariadb://")
	}
	if parsed.Hostname() == "" {
		return nil, fmt.Errorf("mysql uri needs a host")
	}
	config := mysql.NewConfig()
	config.Net = "tcp"
	port := parsed.Port()
	if port == "" {
		port = "3306"
	}
	config.Addr = net.JoinHostPort(parsed.Hostname(), port)
	config.User = parsed.User.Username()
	config.Passwd, _ = parsed.User.Password()
	config.DBName = strings.TrimPrefix(parsed.Path, "/")
	if strings.Contains(config.DBName, "/") {
		return nil, fmt.Errorf("mysql uri: database name must not contain /")
	}
	config.Timeout = 10 * time.Second
	config.Params = map[string]string{}
	for key, values := range parsed.Query() {
		value := values[len(values)-1]
		switch strings.ToLower(key) {
		case "tls":
			switch value {
			case "true", "false", "skip-verify", "preferred":
				config.TLSConfig = value
			default:
				return nil, fmt.Errorf("mysql uri: tls must be true, false, skip-verify or preferred")
			}
		case "timeout":
			timeout, err := time.ParseDuration(value)
			if err != nil || timeout <= 0 || timeout > time.Minute {
				return nil, fmt.Errorf("mysql uri: timeout must be a duration up to 1m, for example 10s")
			}
			config.Timeout = timeout
		default:
			return nil, fmt.Errorf("mysql uri: option %q is not allowed", key)
		}
	}
	if readOnly {
		// The variable was renamed in MySQL 5.7.20 and kept its old name in MariaDB.
		name := "transaction_read_only"
		if maria {
			name = "tx_read_only"
		}
		config.Params[name] = "1"
	}
	return config, nil
}
