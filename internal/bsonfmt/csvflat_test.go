package bsonfmt

import (
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func rawOf(t *testing.T, document bson.D) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The first five cases are the mongo-express csvSpec.
func TestCSVFlat(t *testing.T) {
	t.Parallel()
	id, _ := bson.ObjectIDFromHex("111111111111111111111111")
	tests := []struct {
		name string
		docs []bson.D
		want string
	}{
		{"nested objects", []bson.D{{{Key: "a", Value: bson.D{{Key: "b", Value: int32(2)}}}}}, "\"a.b\"\n2"},
		{"schema difference", []bson.D{{{Key: "b", Value: int32(2)}, {Key: "a", Value: int32(2)}}, {{Key: "c", Value: int32(3)}, {Key: "a", Value: int32(4)}}}, "\"b\",\"a\",\"c\"\n2,2,\n,4,3"},
		{"ObjectId", []bson.D{{{Key: "a", Value: bson.D{{Key: "a", Value: id}}}}}, `"a.a"` + "\n" + `"ObjectId(""111111111111111111111111"")"`},
		{"simple array", []bson.D{{{Key: "a", Value: bson.D{{Key: "b", Value: bson.A{int32(1), int32(2), int32(3)}}}}}}, "\"a.b\"\n\"[1,2,3]\""},
		{"complex array", []bson.D{{{Key: "a", Value: bson.D{{Key: "b", Value: bson.A{bson.D{{Key: "a", Value: int32(2)}}, int32(3)}}}}}}, "\"a.b\"\n\"[{\"\"a\"\":2},3]\""},
		// Beyond the spec.
		{"strings are quoted and escaped", []bson.D{{{Key: "s", Value: "say \"hi\", ok\nnext"}}}, "\"s\"\n\"say \"\"hi\"\", ok\nnext\""},
		{"null bool double int64", []bson.D{{{Key: "n", Value: nil}, {Key: "b", Value: true}, {Key: "d", Value: 1.5}, {Key: "l", Value: int64(1) << 40}}}, "\"n\",\"b\",\"d\",\"l\"\n,true,1.5,1099511627776"},
		{"date", []bson.D{{{Key: "t", Value: bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))}}}, "\"t\"\n\"2025-01-02T03:04:05.000Z\""},
		{"empty nested document stays a cell", []bson.D{{{Key: "e", Value: bson.D{}}}}, "\"e\"\n\"{}\""},
		{"no documents", nil, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var raws []bson.Raw
			for _, document := range test.docs {
				raws = append(raws, rawOf(t, document))
			}
			got, err := CSVFlat(raws)
			if err != nil || got != test.want {
				t.Fatalf("CSVFlat() = %q, %v\nwant %q", got, err, test.want)
			}
		})
	}
}

func TestParseImportAcceptsLinesArraysAndMixtures(t *testing.T) {
	t.Parallel()
	lines := "{\"_id\": {\"$oid\": \"0123456789abcdef01234567\"}, \"n\": {\"$numberLong\": \"5\"}}\n\n{\"n\": 2}\r\n"
	array := "[\n {\"n\": 1},\n {\"n\": 2}\n]"
	mixed := "{\"n\":1}\n[{\"n\":2},{\"n\":3}]\n{\"n\":4}"
	for name, test := range map[string]struct {
		input string
		count int
	}{"lines": {lines, 2}, "array": {array, 2}, "mixed": {mixed, 4}, "bom": {"\xef\xbb\xbf" + lines, 2}, "mongo-express line arrays": {"[{\"a\":1}]\n[{\"a\":2}]", 2}} {
		documents, err := ParseImport([]byte(test.input))
		if err != nil || len(documents) != test.count {
			t.Errorf("%s: got %d documents, %v; want %d", name, len(documents), err, test.count)
		}
	}
	documents, _ := ParseImport([]byte(lines))
	if documents[0].Lookup("n").Int64() != 5 || documents[0].Lookup("_id").Type != bson.TypeObjectID {
		t.Errorf("types not kept: %v", documents[0])
	}
}

func TestParseImportRejectsDamagedFiles(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{
		"empty": "", "whitespace": " \n ", "scalar": "5", "array of scalars": "[1,2]", "truncated": "{\"a\":1}\n{\"a\":",
		"bad ext json": "{\"_id\": {\"$oid\": \"xyz\"}}", "trailing garbage": "{\"a\":1} nope", "csv": "a,b\n1,2",
	} {
		if documents, err := ParseImport([]byte(input)); err == nil {
			t.Errorf("%s: accepted, got %v", name, documents)
		}
	}
	if _, err := ParseImport([]byte("{\"a\":1}\n{\"a\":}")); err == nil || !strings.Contains(err.Error(), "value 2") {
		t.Errorf("error should name the bad value: %v", err)
	}
}

func TestCSVFlatNeutralisesFormulas(t *testing.T) {
	document, err := bson.Marshal(bson.D{
		{Key: "=cmd", Value: "=HYPERLINK(\"http://evil\")"},
		{Key: "plus", Value: "+1+1"}, {Key: "minus", Value: "-2"}, {Key: "at", Value: "@SUM(A1)"},
		{Key: "tab", Value: "\tx"}, {Key: "num", Value: int32(-5)}, {Key: "safe", Value: "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := CSVFlat([]bson.Raw{document})
	if err != nil {
		t.Fatal(err)
	}
	want := "\"'=cmd\",\"plus\",\"minus\",\"at\",\"tab\",\"num\",\"safe\"\n" +
		"\"'=HYPERLINK(\"\"http://evil\"\")\",\"'+1+1\",\"'-2\",\"'@SUM(A1)\",\"'\tx\",-5,\"hello\""
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
