package sqldb

import (
	"strings"
	"testing"
)

func TestMSSQLRejectsUnsafeURIs(t *testing.T) {
	for _, uri := range []string{
		"sqlserver://u@h?database=x&ServerCertificate=/etc/passwd", "sqlserver://u@h?krb5-configfile=/etc/krb5.conf",
		"sqlserver://u@h?dial+timeout=1", "sqlserver://u@h/a/b", "postgres://u@h/db", "sqlserver:///db",
		"sqlserver://u@h?encrypt=maybe", "sqlserver://u@h?TrustServerCertificate=1",
	} {
		if _, err := mssqlParse(uri); err == nil {
			t.Errorf("%q: want an error", uri)
		}
	}
	dsn, err := mssqlParse("mssql://u:p%23w@h:1444/SQLEXPRESS?database=d&encrypt=disable&TrustServerCertificate=true")
	if err != nil || !strings.HasPrefix(dsn, "sqlserver://u:p%23w@h:1444/SQLEXPRESS?") || !strings.Contains(dsn, "app+name=datahelmsman") {
		t.Fatalf("dsn: %q %v", dsn, err)
	}
}

func TestMSSQLQuotingAndPaging(t *testing.T) {
	d := mssqlDialect{}
	if got := d.QuoteTable("a]b", "c"); got != "[a]]b].[c]" {
		t.Fatalf("quote: %s", got)
	}
	if got := d.Page(10, 20, true); got != " OFFSET 20 ROWS FETCH NEXT 10 ROWS ONLY" {
		t.Fatalf("ordered page: %q", got)
	}
	if got := d.Page(10, 0, false); got != " ORDER BY (SELECT NULL) OFFSET 0 ROWS FETCH NEXT 10 ROWS ONLY" {
		t.Fatalf("unordered page: %q", got)
	}
	if d.Placeholder(3) != "@p3" {
		t.Fatal("placeholder")
	}
	list := d.selectList(TableInfo{Columns: []Column{{Name: "id", Type: "int"}, {Name: "u]", Type: "uniqueidentifier"}, {Name: "t", Type: "datetime2(3)"}}})
	if list != "[id], CONVERT(varchar(36), [u]]]) AS [u]]], CONVERT(varchar(40), [t], 126) AS [t]" {
		t.Fatalf("select list: %s", list)
	}
	if got := d.valueExpr(Column{Name: "n", Type: "nvarchar(max)"}); !strings.Contains(got, "REPLACE(CAST([n] AS nvarchar(max))") {
		t.Fatalf("text literal: %s", got)
	}
}

func TestMSSQLTypeAliases(t *testing.T) {
	got, err := CheckType(mssqlDialect{}, "Integer")
	if err != nil || got != "int" {
		t.Fatalf("integer: %q %v", got, err)
	}
	if got, err := CheckType(mssqlDialect{}, "double precision"); err != nil || got != "float" {
		t.Fatalf("double precision: %q %v", got, err)
	}
}
