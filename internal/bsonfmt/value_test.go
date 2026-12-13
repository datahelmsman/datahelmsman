package bsonfmt

import (
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestFormatValue(t *testing.T) {
	t.Parallel()
	id, _ := bson.ObjectIDFromHex("0123456789abcdef01234567")
	raw, err := bson.Marshal(bson.D{
		{Key: "s", Value: "text"}, {Key: "n", Value: int32(4)}, {Key: "id", Value: id},
		{Key: "arr", Value: bson.A{int32(1), "x"}}, {Key: "big", Value: strings.Repeat("x", 100)},
	})
	if err != nil {
		t.Fatal(err)
	}
	document := bson.Raw(raw)
	tests := map[string]string{
		"s":   "text",
		"n":   "4",
		"id":  `{"$oid":"0123456789abcdef01234567"}`,
		"arr": `[1,"x"]`,
	}
	for key, want := range tests {
		if got := FormatValue(document.Lookup(key), 1000); got != want {
			t.Errorf("FormatValue(%s) = %q, want %q", key, got, want)
		}
	}
	if got := FormatValue(document.Lookup("big"), 50); !strings.Contains(got, "LARGE PROPERTY") {
		t.Errorf("FormatValue(big) = %q", got)
	}
}
