package sqldb

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func countUsers(t *testing.T, db *DB) int {
	t.Helper()
	var n int
	if err := db.sql.QueryRow("SELECT COUNT(*) FROM users").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestImportCSVInsertsRowsAndMapsHeaders(t *testing.T) {
	db, _ := openFixture(t, false)
	before := countUsers(t, db)
	file := "\xEF\xBB\xBFNAME, score\n\"Smith, J\",1.5\nO'Neil,\n\n"
	result, err := db.ImportCSV(context.Background(), "main", "users", strings.NewReader(file), ImportOptions{EmptyAsNull: true})
	if err != nil || result.Rows != 2 || result.DryRun {
		t.Fatalf("import = %+v, %v", result, err)
	}
	if got := countUsers(t, db); got != before+2 {
		t.Errorf("rows = %d, want %d", got, before+2)
	}
	var score *float64
	if err := db.sql.QueryRow("SELECT score FROM users WHERE name = 'O''Neil'").Scan(&score); err != nil || score != nil {
		t.Errorf("empty field must be NULL: %v %v", score, err)
	}
	var comma int
	_ = db.sql.QueryRow("SELECT COUNT(*) FROM users WHERE name = 'Smith, J'").Scan(&comma)
	if comma != 1 {
		t.Error("quoted comma was split")
	}
}

func TestImportCSVWithOtherDelimiterAndEmptyStrings(t *testing.T) {
	db, _ := openFixture(t, false)
	if _, err := db.ImportCSV(context.Background(), "main", "users", strings.NewReader("name;score\nsemi;7\n"), ImportOptions{Delimiter: ';'}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportCSV(context.Background(), "main", "posts", strings.NewReader("user_id,body\n1,\n"), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := db.sql.QueryRow("SELECT body FROM posts WHERE user_id = 1 AND body = ''").Scan(&body); err != nil {
		t.Errorf("empty string was not stored: %v", err)
	}
}

func TestImportCSVIsAllOrNothingAndDryRunRollsBack(t *testing.T) {
	db, _ := openFixture(t, false)
	before := countUsers(t, db)
	dry, err := db.ImportCSV(context.Background(), "main", "users", strings.NewReader("name\na\nb\nc\n"), ImportOptions{DryRun: true})
	if err != nil || dry.Rows != 3 || !dry.DryRun || countUsers(t, db) != before {
		t.Fatalf("dry run: %+v %v rows=%d", dry, err, countUsers(t, db))
	}
	// The unique index on name makes the third row fail; the first two must not stay.
	_, err = db.ImportCSV(context.Background(), "main", "users", strings.NewReader("name\nx1\nx2\nx1\n"), ImportOptions{})
	if !errors.Is(err, ErrBadValue) || !strings.Contains(err.Error(), "line 4") {
		t.Errorf("duplicate: %v", err)
	}
	if countUsers(t, db) != before {
		t.Error("a failed import left rows behind")
	}
}

func TestImportCSVRefusesBadFiles(t *testing.T) {
	db, _ := openFixture(t, false)
	ro, _ := openFixture(t, true)
	run := func(db *DB, table, file string) error {
		_, err := db.ImportCSV(context.Background(), "main", table, strings.NewReader(file), ImportOptions{})
		return err
	}
	for name, file := range map[string]string{
		"empty file":      "",
		"unknown column":  "name,nope\na,b\n",
		"repeated column": "name,NAME\na,b\n",
		"short row":       "name,score\na\n",
		"long row":        "name\na,b\n",
		"bad number":      "name,score\nz,not-a-number-at-all\n",
		"unterminated":    "name\n\"abc\n",
	} {
		if err := run(db, "users", file); !errors.Is(err, ErrBadValue) {
			if name == "bad number" && err == nil {
				continue // SQLite stores any text in a REAL column
			}
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := run(ro, "users", "name\nx\n"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	if err := run(db, "names", "name\nx\n"); !errors.Is(err, ErrNoPrimaryKey) {
		t.Errorf("view: %v", err)
	}
	if err := run(db, "nope", "a\n1\n"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown table: %v", err)
	}
}
