package cql

import (
	"errors"
	"testing"
)

func TestPolicy(t *testing.T) {
	for _, tc := range []struct {
		text string
		p    Policy
		want error
	}{
		{"SELECT * FROM ks.t", Policy{ReadOnly: true}, nil},
		{"  -- note\n select 1 from ks.t", Policy{ReadOnly: true}, nil},
		{"/* x */ INSERT INTO ks.t (a) VALUES (1)", Policy{ReadOnly: true}, ErrForbidden},
		{"DROP TABLE ks.t", Policy{NoDelete: true}, ErrForbidden},
		{"truncate ks.t", Policy{NoDelete: true}, ErrForbidden},
		{"BEGIN BATCH DELETE FROM ks.t WHERE a=1; APPLY BATCH", Policy{NoDelete: true}, ErrForbidden},
		{"INSERT INTO ks.t (a) VALUES (1)", Policy{NoDelete: true}, nil},
		{"USE ks", Policy{}, ErrForbidden},
		{"CREATE ROLE x WITH PASSWORD='y'", Policy{}, ErrForbidden},
		{"GRANT ALL ON KEYSPACE ks TO x", Policy{}, ErrForbidden},
		{"CREATE TABLE ks.t (a int PRIMARY KEY)", Policy{}, nil},
		{"-- only a comment", Policy{}, ErrBadInput},
	} {
		if err := tc.p.Check(tc.text); !errors.Is(err, tc.want) && (tc.want != nil || err != nil) {
			t.Errorf("%q with %+v: err = %v, want %v", tc.text, tc.p, err, tc.want)
		}
	}
}

func TestParseURIAllowsOnlyKnownOptions(t *testing.T) {
	if _, err := ParseURI("cassandra://u:p@h:9042/ks?tls=true", nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"cassandra://h?bogus=1", "http://h", "cassandra://"} {
		if _, err := ParseURI(bad, nil); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDDLRendersKeys(t *testing.T) {
	st := Structure{Keyspace: "ks", Table: "t", Columns: []Column{
		{Name: "a", Type: "int", Kind: "partition key"}, {Name: "b", Type: "text", Kind: "clustering", Descending: true}, {Name: "c", Type: "text", Kind: "regular"}}}
	want := "CREATE TABLE \"ks\".\"t\" (\n  \"a\" int,\n  \"b\" text,\n  \"c\" text,\n  PRIMARY KEY (\"a\", \"b\")\n) WITH CLUSTERING ORDER BY (\"b\" DESC);"
	if got := st.DDL(); got != want {
		t.Errorf("DDL =\n%s\nwant\n%s", got, want)
	}
}
