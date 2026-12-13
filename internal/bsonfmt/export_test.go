package bsonfmt

import (
	"bufio"
	"bytes"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func mustExportRaw(t *testing.T, value any) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestExportJSONLines(t *testing.T) {
	t.Parallel()

	documents := []bson.Raw{
		mustExportRaw(t, bson.D{{Key: "_id", Value: 1}, {Key: "name", Value: `has "quotes"`}}),
		mustExportRaw(t, bson.D{{Key: "_id", Value: 2}, {Key: "when", Value: int64(9007199254740993)}}),
	}
	output, err := ExportJSONLines(documents)
	if err != nil {
		t.Fatalf("ExportJSONLines() error = %v", err)
	}
	lines := bufio.NewScanner(bytes.NewReader(output))
	count := 0
	for lines.Scan() {
		count++
		parsed, err := ParseCanonical(lines.Text())
		if err != nil {
			t.Fatalf("line %d is not parseable Extended JSON: %v (%q)", count, err, lines.Text())
		}
		_ = parsed
	}
	if count != 2 {
		t.Fatalf("ExportJSONLines() wrote %d lines, want 2", count)
	}
}

func TestExportCSV(t *testing.T) {
	t.Parallel()

	documents := []bson.Raw{
		mustExportRaw(t, bson.D{
			{Key: "_id", Value: 1},
			{Key: "name", Value: `Ada "the countess" Lovelace`},
			{Key: "nested", Value: (bson.D{{Key: "city", Value: "London"}})},
		}),
		mustExportRaw(t, bson.D{{Key: "_id", Value: 2}, {Key: "name", Value: "Grace Hopper"}}),
	}
	output, err := ExportCSV(documents)
	if err != nil {
		t.Fatalf("ExportCSV() error = %v", err)
	}
	want := "_id,name,nested\n" +
		`1,"Ada ""the countess"" Lovelace","{""city"":""London""}"` + "\n" +
		"2,Grace Hopper,\n"
	if string(output) != want {
		t.Fatalf("ExportCSV() = %q, want %q", output, want)
	}
}
