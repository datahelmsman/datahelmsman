package sqldb

import (
	"errors"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/sqldb/sqlcheck"
)

func TestMySQLParse(t *testing.T) {
	config, err := mysqlParse("mysql://app:p%40ss%2Fw@db.example:3307/shop?tls=skip-verify&timeout=5s", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if config.Addr != "db.example:3307" || config.User != "app" || config.Passwd != "p@ss/w" || config.DBName != "shop" ||
		config.TLSConfig != "skip-verify" || config.Timeout.Seconds() != 5 || config.Params["transaction_read_only"] != "1" {
		t.Fatalf("config: %+v", config)
	}
	maria, err := mysqlParse("mariadb://u@h", true, true)
	if err != nil || maria.Addr != "h:3306" || maria.Params["tx_read_only"] != "1" {
		t.Fatalf("mariadb: %+v %v", maria, err)
	}
	for _, uri := range []string{
		"postgres://u@h/db", "mysql:///db", "mysql://u@h/a/b",
		"mysql://u@h/db?allowAllFiles=true", "mysql://u@h/db?allowLoadLocalInfile=true", "mysql://u@h/db?multiStatements=true",
		"mysql://u@h/db?tls=custom", "mysql://u@h/db?timeout=forever", "mysql://u@h/db?sql_mode=ANSI",
	} {
		if _, err := mysqlParse(uri, false, false); err == nil {
			t.Errorf("%s should be refused", uri)
		}
	}
}

func TestMySQLQuoting(t *testing.T) {
	d := mysqlDialect{}
	if got := d.QuoteTable("a`b", "c"); got != "`a``b`.`c`" {
		t.Fatalf("quote: %s", got)
	}
	if got := d.valueExpr(Column{Name: "x", Type: "longblob"}); !strings.Contains(got, "HEX(`x`)") {
		t.Fatalf("blob: %s", got)
	}
	if got := d.valueExpr(Column{Name: "x", Type: "varchar(10)"}); got != "QUOTE(`x`)" {
		t.Fatalf("text: %s", got)
	}
	if got := d.keyArg(Column{Type: "bigint(20) unsigned"}, "18446744073709551615"); got != uint64(18446744073709551615) {
		t.Fatalf("unsigned key: %#v", got)
	}
	if got := d.keyArg(Column{Type: "int"}, "x"); got != "x" {
		t.Fatalf("non-number key: %#v", got)
	}
	if got := d.keyArg(Column{Type: "varchar(10)"}, "7"); got != "7" {
		t.Fatalf("text key: %#v", got)
	}
}

func TestMySQLFragmentsAndComments(t *testing.T) {
	opts := mysqlDialect{}.CheckOptions()
	for _, text := range []string{"id = 1 # hide", "id = 1 /*! OR 1=1 */", "id = 1; DROP TABLE t", "a = 'x\\\\' ; DROP TABLE t"} {
		if err := sqlcheck.Fragment(text, opts, false); err == nil {
			t.Errorf("%q should be refused", text)
		}
	}
	if err := sqlcheck.Fragment("name = 'it\\'s' AND `a b` > 3", opts, false); err != nil {
		t.Errorf("valid fragment refused: %v", err)
	}
	if _, err := sqlcheck.Tokenize("SELECT 1 /*!50000 , 2 */", opts); !errors.Is(err, sqlcheck.ErrExecutableComment) {
		t.Errorf("executable comment: %v", err)
	}
}
