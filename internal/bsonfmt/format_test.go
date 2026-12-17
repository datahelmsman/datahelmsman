package bsonfmt

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestFormatRelaxedExtendedJSON(t *testing.T) {
	t.Parallel()

	objectID := bson.NewObjectID()
	raw, err := bson.Marshal(bson.D{
		{Key: "name", Value: "example"},
		{Key: "id", Value: objectID},
		{Key: "created", Value: time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC)},
		{Key: "payload", Value: bson.Binary{Subtype: 0x80, Data: []byte{1, 2, 3}}},
	})
	if err != nil {
		t.Fatalf("marshal test document: %v", err)
	}

	formatted, err := Format(raw)
	if err != nil {
		t.Fatalf("Format() error: %v", err)
	}
	for _, want := range []string{
		"\n  \"name\": \"example\"",
		`"$oid": "` + objectID.Hex() + `"`,
		`"$date": "2025-01-02T03:04:05Z"`,
		`"$binary"`,
		`"subType": "80"`,
	} {
		if !strings.Contains(formatted, want) {
			t.Errorf("Format() = %q, want substring %q", formatted, want)
		}
	}
}

func TestFormatInvalidBSON(t *testing.T) {
	t.Parallel()

	if _, err := Format(bson.Raw{1, 2, 3}); err == nil {
		t.Fatal("Format() error = nil, want invalid BSON error")
	}
}

func TestFormatPreviewBoundsLargeDocuments(t *testing.T) {
	t.Parallel()

	raw, err := bson.Marshal(bson.D{
		{Key: "_id", Value: "large"},
		{Key: "payload", Value: strings.Repeat("x", 1024*1024)},
	})
	if err != nil {
		t.Fatalf("marshal test document: %v", err)
	}

	formatted, err := FormatPreview(raw)
	if err != nil {
		t.Fatalf("FormatPreview() error: %v", err)
	}
	if len(formatted) >= fullDocumentLimit {
		t.Fatalf("len(FormatPreview()) = %d, want less than %d", len(formatted), fullDocumentLimit)
	}
	for _, want := range []string{"value omitted from preview", "$datahelmsmanPreview", "raw bytes"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("FormatPreview() = %q, want substring %q", formatted, want)
		}
	}
}

func TestFormatPreviewLimitsFieldTraversal(t *testing.T) {
	t.Parallel()

	document := make(bson.D, 10_000)
	for index := range document {
		document[index] = bson.E{Key: fmt.Sprintf("field-%05d", index), Value: index}
	}
	raw, err := bson.Marshal(document)
	if err != nil {
		t.Fatalf("marshal test document: %v", err)
	}

	formatted, err := FormatPreview(raw)
	if err != nil {
		t.Fatalf("FormatPreview() error: %v", err)
	}
	if !strings.Contains(formatted, "field-00031") {
		t.Fatalf("FormatPreview() omitted the final allowed field: %q", formatted)
	}
	if strings.Contains(formatted, "field-00032") {
		t.Fatalf("FormatPreview() included a field beyond the limit: %q", formatted)
	}
}

func BenchmarkFormatPreviewManyFields(b *testing.B) {
	document := make(bson.D, 100_000)
	for index := range document {
		document[index] = bson.E{Key: fmt.Sprintf("field-%06d", index), Value: index}
	}
	raw, err := bson.Marshal(document)
	if err != nil {
		b.Fatalf("marshal benchmark document: %v", err)
	}

	b.ResetTimer()
	for range b.N {
		if _, err := FormatPreview(raw); err != nil {
			b.Fatal(err)
		}
	}
}
