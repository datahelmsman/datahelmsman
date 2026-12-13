package bsonfmt

import (
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestCanonicalRoundTripPreservesTypes(t *testing.T) {
	t.Parallel()

	objectID := bson.NewObjectIDFromTimestamp(time.Unix(1735689600, 0))
	document, err := bson.Marshal(bson.D{
		{Key: "_id", Value: objectID},
		{Key: "name", Value: "Ada Lovelace"},
		{Key: "createdAt", Value: time.Unix(1735689600, 0).UTC()},
		{Key: "count", Value: int32(7)},
		{Key: "big", Value: int64(9007199254740993)},
		{Key: "price", Value: mustDecimal(t, "19.99")},
		{Key: "blob", Value: bson.Binary{Subtype: 0x80, Data: []byte{1, 2, 3}}},
		{Key: "nested", Value: bson.D{
			{Key: "active", Value: true},
			{Key: "tags", Value: bson.A{"go", "mongodb"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	text, err := Canonical(document)
	if err != nil {
		t.Fatalf("Canonical() error = %v", err)
	}
	if !strings.Contains(text, `"$oid"`) || !strings.Contains(text, `"$date"`) ||
		!strings.Contains(text, `"$numberDecimal"`) || !strings.Contains(text, `"$numberLong"`) {
		t.Fatalf("Canonical() = %s, want typed canonical values", text)
	}

	parsed, err := ParseCanonical(text)
	if err != nil {
		t.Fatalf("ParseCanonical() error = %v", err)
	}
	if string(parsed) != string(document) {
		t.Fatalf("round trip changed the document:\n got %x\nwant %x", parsed, document)
	}
}

func TestParseCanonicalRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	if _, err := ParseCanonical(""); err == nil {
		t.Fatal("empty text parsed")
	}
	if _, err := ParseCanonical("{not json"); err == nil {
		t.Fatal("malformed JSON parsed")
	}
	// Unknown "$" wrappers are kept as literal keys rather than rejected, so
	// the parse must at least round-trip them as plain subdocuments.
	parsed, err := ParseCanonical(`{"unknown": {"$nope": 1}}`)
	if err != nil {
		t.Fatalf("unknown type wrapper rejected: %v", err)
	}
	if key, _ := parsed.Lookup("unknown").DocumentOK(); true {
		if _, err := key.LookupErr("$nope"); err != nil {
			t.Fatalf("unknown wrapper not preserved: %v", err)
		}
	}
	if _, err := ParseCanonical(`[1, 2]`); err == nil {
		t.Fatal("array parsed as a document")
	}
	if _, err := Canonical(bson.Raw{}); err == nil {
		t.Fatal("empty document encoded")
	}
}

func mustDecimal(t *testing.T, value string) bson.Decimal128 {
	t.Helper()
	parsed, err := bson.ParseDecimal128(value)
	if err != nil {
		t.Fatalf("ParseDecimal128(%q): %v", value, err)
	}
	return parsed
}

func TestParsePipeline(t *testing.T) {
	t.Parallel()

	pipeline, err := ParsePipeline(`[{"$match": {"kind": "x"}}, {"$sort": {"_id": -1}}, {"$limit": 5}]`)
	if err != nil {
		t.Fatalf("ParsePipeline() error = %v", err)
	}
	if len(pipeline) != 3 {
		t.Fatalf("pipeline stages = %d, want 3", len(pipeline))
	}
	first, ok := pipeline[0].(bson.D)
	if !ok || first[0].Key != "$match" {
		t.Fatalf("first stage = %#v", pipeline[0])
	}

	for _, invalid := range []string{"", "  ", "{}", "[]", "[1]", "[{\"$match\": {}}", "not json"} {
		if _, err := ParsePipeline(invalid); err == nil {
			t.Fatalf("ParsePipeline(%q) succeeded", invalid)
		}
	}
}
