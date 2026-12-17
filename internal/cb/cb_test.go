package cb

import (
	"errors"
	"testing"
)

func TestParseURI(t *testing.T) {
	ep, user, pw, skip, err := ParseURI("couchbase://u:p@h?tls=true&skip_verify=true")
	if err != nil || ep != "https://h:18093" || user != "u" || pw != "p" || !skip {
		t.Fatalf("%v %v %v %v %v", ep, user, pw, skip, err)
	}
	if ep, _, _, _, _ := ParseURI("couchbase://h:9000"); ep != "http://h:9000" {
		t.Errorf("ep = %s", ep)
	}
	for _, bad := range []string{"redis://h", "couchbase://", "couchbase://h?x=1"} {
		if _, _, _, _, err := ParseURI(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestPolicy(t *testing.T) {
	cases := []struct {
		p    Policy
		text string
		want error
	}{
		{Policy{}, "SELECT * FROM a", nil},
		{Policy{}, "", ErrBadInput},
		{Policy{}, "GRANT x", ErrForbidden},
		{Policy{NoDelete: true}, "delete from `a`", ErrForbidden},
		{Policy{NoDelete: true}, "SELECT 'delete' AS x", nil},
		{Policy{NoDelete: true}, "DROP COLLECTION a", ErrForbidden},
		{Policy{NoDelete: true}, "UPDATE a SET x = 1", nil},
	}
	for _, tc := range cases {
		if err := tc.p.Check(tc.text); !errors.Is(err, tc.want) && (tc.want != nil || err != nil) {
			t.Errorf("%+v %q: %v, want %v", tc.p, tc.text, err, tc.want)
		}
	}
}

func TestTabulate(t *testing.T) {
	page := tabulate(nil)
	if len(page.Rows) != 0 {
		t.Error("rows")
	}
}
