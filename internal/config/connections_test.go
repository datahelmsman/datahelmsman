package config

import (
	"strings"
	"testing"
)

func TestConnectionValidateAndRedact(t *testing.T) {
	good := Connection{Name: "dev", URI: "mongodb://u:pw@h:27017/?authSource=admin"}
	if err := good.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if strings.Contains(good.Redacted(), "pw") {
		t.Fatalf("Redacted() = %q leaks password", good.Redacted())
	}
	for _, bad := range []Connection{{URI: good.URI}, {Name: "a/b", URI: good.URI}, {Name: "x", URI: "http://h"}, {Name: "x", URI: "mongodb://"}} {
		if bad.Validate() == nil {
			t.Errorf("Validate(%+v) = nil, want error", bad)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	store := NewStoreAt(t.TempDir() + "/c.json")
	if _, err := store.Upsert(Connection{Name: "a", URI: "mongodb://h"}); err != nil {
		t.Fatal(err)
	}
	if found, ok, err := store.Find("a"); err != nil || !ok || found.URI != "mongodb://h" {
		t.Fatalf("Find() = %+v %v %v", found, ok, err)
	}
	if deleted, err := store.Delete("a"); err != nil || !deleted {
		t.Fatalf("Delete() = %v %v", deleted, err)
	}
}

func TestConnectionKinds(t *testing.T) {
	good := []Connection{
		{Name: "pg", Kind: KindPostgres, URI: "postgres://u:pw@h:5432/db"},
		{Name: "pg2", Kind: KindPostgres, URI: "postgresql://u@h/db"},
		{Name: "my", Kind: KindMySQL, URI: "mysql://u:pw@h:3306/db"},
		{Name: "maria", Kind: KindMariaDB, URI: "mariadb://u@h/db"},
		{Name: "ms", Kind: KindMSSQL, URI: "sqlserver://u:pw@h:1433?database=db"},
		{Name: "ms2", Kind: KindMSSQL, URI: "mssql://u@h"},
		{Name: "ora", Kind: KindOracle, URI: "oracle://u:pw@h:1521/SVC"},
		{Name: "fb", Kind: KindFirebird, URI: "firebird://u:pw@h:3050/db"},
		{Name: "ls", Kind: KindLibSQL, URI: "libsql://h:8080"},
		{Name: "ex", Kind: KindExasol, URI: "exasol://u:pw@h:8563/S"},
		{Name: "h2", Kind: KindH2, URI: "postgres://sa@h:5435/test"},
		{Name: "cass", Kind: KindCassandra, URI: "cassandra://h:9042"},
		{Name: "cb", Kind: KindCouchbase, URI: "couchbase://u:pw@h:8093"},
		{Name: "lite", Kind: KindSQLite, URI: "app.db"},
		{Name: "lite2", Kind: KindSQLite, URI: "team/app.db"},
	}
	for _, c := range good {
		if err := c.Validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	bad := []Connection{
		{Name: "x", Kind: KindPostgres, URI: "mongodb://h"},
		{Name: "x", Kind: KindMongo, URI: "postgres://h"},
		{Name: "x", Kind: "db2", URI: "db2://h"},
		{Name: "x", Kind: KindOracle, URI: "postgres://h"},
		{Name: "x", Kind: KindCassandra, URI: "redis://h"},
		{Name: "x", Kind: KindMySQL, URI: "postgres://h/db"},
		{Name: "x", Kind: KindMSSQL, URI: "mysql://h/db"},
		{Name: "x", Kind: KindSQLite, URI: ""},
		{Name: "x", Kind: KindSQLite, URI: "../app.db"},
		{Name: "x", Kind: KindSQLite, URI: "a/../../app.db"},
		{Name: "x", Kind: KindSQLite, URI: "/etc/passwd"},
		{Name: "x", Kind: KindSQLite, URI: "file:app.db?mode=memory"},
		{Name: "x", Kind: KindSQLite, URI: "a\\b.db"},
		{Name: "x", Kind: KindSQLite, URI: "a//b.db"},
	}
	for _, c := range bad {
		if c.Validate() == nil {
			t.Errorf("%+v: want an error", c)
		}
	}
	if (Connection{Name: "pg", Kind: KindPostgres, URI: "postgres://u:pw@h/db"}).Redacted() == "postgres://u:pw@h/db" {
		t.Error("postgres password not redacted")
	}
	if (Connection{}).EffectiveKind() != KindMongo || !IsSQL(KindSQLite) || IsSQL("") || IsSQL(KindMongo) {
		t.Error("kind helpers")
	}
}

func TestSQLiteLocationRulesDependOnTheEdition(t *testing.T) {
	c := Connection{Name: "db", Kind: KindSQLite, URI: "/home/me/data.db"}
	if c.Validate() == nil {
		t.Errorf("a server must refuse absolute SQLite paths")
	}
	if err := c.ValidateFor(true); err != nil {
		t.Errorf("desktop edition: %v", err)
	}
	c.URI = `C:\Users\me\data.db`
	if err := c.ValidateFor(true); err != nil {
		t.Errorf("desktop edition, Windows path: %v", err)
	}
	c.URI = " "
	if c.ValidateFor(true) == nil {
		t.Errorf("an empty path is not a location")
	}
}
