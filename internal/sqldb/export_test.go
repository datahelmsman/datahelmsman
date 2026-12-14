package sqldb

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func exportToString(t *testing.T, db *DB, request ReadRequest, format string) string {
	t.Helper()
	var out bytes.Buffer
	if err := db.Export(context.Background(), "main", "users", request, format, &out); err != nil {
		t.Fatalf("export %s: %v", format, err)
	}
	return out.String()
}

func TestExportCSV(t *testing.T) {
	db, _ := openFixture(t, true)
	text := exportToString(t, db, ReadRequest{Where: "id <= 3", Sort: []SortKey{{Column: "id", Desc: true}}}, ExportCSV)
	records, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 4 || strings.Join(records[0], ",") != "id,name,score,data" {
		t.Fatalf("records = %v", records)
	}
	if records[1][0] != "3" || records[3][0] != "1" {
		t.Errorf("order = %v", records)
	}
	all := exportToString(t, db, ReadRequest{}, ExportCSV)
	if got := strings.Count(all, "\n"); got != 27 { // header + 26 users, no paging
		t.Errorf("lines = %d, want 27", got)
	}
}

func TestExportJSON(t *testing.T) {
	db, _ := openFixture(t, true)
	var rows []map[string]any
	if err := json.Unmarshal([]byte(exportToString(t, db, ReadRequest{Where: "id <= 2"}, ExportJSON)), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0]["name"] != "user01" || rows[0]["id"].(float64) != 1 || rows[0]["data"] != nil {
		t.Errorf("rows = %v", rows)
	}
	var empty []any
	if err := json.Unmarshal([]byte(exportToString(t, db, ReadRequest{Where: "id < 0"}, ExportJSON)), &empty); err != nil || len(empty) != 0 {
		t.Errorf("empty array: %v %v", empty, err)
	}
	lines := strings.Split(strings.TrimSpace(exportToString(t, db, ReadRequest{Where: "id <= 2"}, ExportLines)), "\n")
	if len(lines) != 2 || !json.Valid([]byte(lines[0])) {
		t.Errorf("lines = %q", lines)
	}
	blob := exportToString(t, db, ReadRequest{Where: "name IS NULL"}, ExportLines)
	if !strings.Contains(blob, `"data":"0x00ff"`) {
		t.Errorf("binary = %s", blob)
	}
}

func TestExportSQL(t *testing.T) {
	db, _ := openFixture(t, true)
	script := exportToString(t, db, ReadRequest{Where: "id <= 2"}, ExportSQL)
	if !strings.Contains(script, `INSERT INTO "users"`) || strings.Contains(script, "CREATE TABLE") || strings.Count(script, "'user0") != 2 {
		t.Errorf("script = %s", script)
	}
}

func TestExportRejectsBadInput(t *testing.T) {
	db, _ := openFixture(t, true)
	var out bytes.Buffer
	if err := db.Export(context.Background(), "main", "users", ReadRequest{}, "xml", &out); !errors.Is(err, ErrUnsupported) {
		t.Errorf("format: %v", err)
	}
	if err := db.Export(context.Background(), "main", "users", ReadRequest{Where: "1; DROP TABLE users"}, ExportCSV, &out); !errors.Is(err, ErrBadFilter) {
		t.Errorf("filter: %v", err)
	}
	if err := db.Export(context.Background(), "main", "nope", ReadRequest{}, ExportCSV, &out); !errors.Is(err, ErrNotFound) {
		t.Errorf("table: %v", err)
	}
}

func TestExportQuery(t *testing.T) {
	db, _ := openFixture(t, false)
	var out bytes.Buffer
	if err := db.ExportQuery(context.Background(), "SELECT id, name AS who FROM users WHERE id <= 2 ORDER BY id;", ExportCSV, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "id,who\n1,user01\n2,user02\n" {
		t.Errorf("csv = %q", out.String())
	}
	for _, bad := range []string{"DELETE FROM users", "SELECT 1; SELECT 2", ""} {
		out.Reset()
		err := db.ExportQuery(context.Background(), bad, ExportJSON, &out)
		if !errors.Is(err, ErrBadSQL) && !errors.Is(err, ErrForbidden) {
			t.Errorf("%q: err = %v", bad, err)
		}
		if out.Len() != 0 {
			t.Errorf("%q wrote %q", bad, out.String())
		}
	}
	if err := db.ExportQuery(context.Background(), "SELECT 1", ExportSQL, &out); !errors.Is(err, ErrUnsupported) {
		t.Errorf("sql format: %v", err)
	}
}
