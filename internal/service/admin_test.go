package service

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"somedb_123123", "somedb-123123", "SOME_DB-1231", "SOMEDB&1231"} {
		if err := ValidateDatabaseName(name); err != nil {
			t.Errorf("ValidateDatabaseName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", "somedb 123123", "SOME$DB1231", "SOMEDB<1231", "SOMEDB>1231", strings.Repeat("1234567890", 7), `SOMEDB"123`, "a.b", "a/b"} {
		if err := ValidateDatabaseName(name); !errors.Is(err, ErrBadName) {
			t.Errorf("ValidateDatabaseName(%q) = %v, want ErrBadName", name, err)
		}
	}
	for _, name := range []string{"users", "_x", "-x", "/x", "a.b-c/d_e", "A1"} {
		if err := ValidateCollectionName(name); err != nil {
			t.Errorf("ValidateCollectionName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", "1abc", ".abc", "a b", "a$b", "system$"} {
		if err := ValidateCollectionName(name); !errors.Is(err, ErrBadName) {
			t.Errorf("ValidateCollectionName(%q) = %v, want ErrBadName", name, err)
		}
	}
}
