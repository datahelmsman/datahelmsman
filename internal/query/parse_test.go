package query

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestParseEmptyDocumentsAndWhitespaceLimit(t *testing.T) {
	t.Parallel()

	got, fieldErrors := Parse(" \n", "", "\t", " 50 \n")
	if !fieldErrors.Valid() {
		t.Fatalf("Parse() errors = %+v", fieldErrors)
	}
	if !reflect.DeepEqual(got.Filter(), bson.D{}) || !reflect.DeepEqual(got.Projection(), bson.D{}) || !reflect.DeepEqual(got.Sort(), bson.D{}) {
		t.Fatalf("empty inputs did not produce empty documents: %#v %#v %#v", got.Filter(), got.Projection(), got.Sort())
	}
	if got.Limit() != 50 {
		t.Fatalf("Limit() = %d, want 50", got.Limit())
	}
}

func TestParseRelaxedExtendedJSONTypes(t *testing.T) {
	t.Parallel()

	input := `{
		"id": {"$oid": "0123456789abcdef01234567"},
		"when": {"$date": "2025-01-02T03:04:05Z"},
		"amount": {"$numberDecimal": "12.50"},
		"count": {"$numberLong": "9007199254740993"}
	}`
	got, fieldErrors := Parse(input, `{ "name": 1 }`, `{ "when": -1 }`, "200")
	if !fieldErrors.Valid() {
		t.Fatalf("Parse() errors = %+v", fieldErrors)
	}

	filter := got.Filter()
	if _, ok := valueFor(filter, "id").(bson.ObjectID); !ok {
		t.Fatalf("id type = %T, want bson.ObjectID", valueFor(filter, "id"))
	}
	if _, ok := valueFor(filter, "when").(bson.DateTime); !ok {
		t.Fatalf("when type = %T, want bson.DateTime", valueFor(filter, "when"))
	}
	if _, ok := valueFor(filter, "amount").(bson.Decimal128); !ok {
		t.Fatalf("amount type = %T, want bson.Decimal128", valueFor(filter, "amount"))
	}
	if count, ok := valueFor(filter, "count").(int64); !ok || count != 9007199254740993 {
		t.Fatalf("count = %#v (%T), want int64", valueFor(filter, "count"), valueFor(filter, "count"))
	}
}

func TestParseNestedShorthandAndWhitespace(t *testing.T) {
	t.Parallel()

	input := `{
		"_id": ObjectId ( "0123456789abcdef01234567" ),
		"nested": {"values": [ISODate( "2025-01-02T03:04:05.123Z" ), {"other": ObjectId("abcdefabcdefabcdefabcdef")}]}
	}`
	got, fieldErrors := Parse(input, `{}`, `{}`, "1")
	if !fieldErrors.Valid() {
		t.Fatalf("Parse() errors = %+v", fieldErrors)
	}

	filter := got.Filter()
	if _, ok := valueFor(filter, "_id").(bson.ObjectID); !ok {
		t.Fatalf("_id type = %T, want bson.ObjectID", valueFor(filter, "_id"))
	}
	nested := valueFor(filter, "nested").(bson.D)
	values := valueFor(nested, "values").(bson.A)
	date, ok := values[0].(bson.DateTime)
	if !ok {
		t.Fatalf("nested date type = %T, want bson.DateTime", values[0])
	}
	wantDate := bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 3, 4, 5, 123_000_000, time.UTC))
	if date != wantDate {
		t.Fatalf("nested date = %v, want %v", date, wantDate)
	}
	if _, ok := valueFor(values[1].(bson.D), "other").(bson.ObjectID); !ok {
		t.Fatalf("nested object ID type = %T, want bson.ObjectID", valueFor(values[1].(bson.D), "other"))
	}
}

func TestParseDoesNotRewriteStrings(t *testing.T) {
	t.Parallel()

	message := `literal ObjectId("not-an-id") and ISODate("not-a-date") and Mystery("x")`
	input := `{"message": "literal ObjectId(\"not-an-id\") and ISODate(\"not-a-date\") and Mystery(\"x\")"}`
	got, fieldErrors := Parse(input, `{}`, `{}`, "10")
	if !fieldErrors.Valid() {
		t.Fatalf("Parse() errors = %+v", fieldErrors)
	}
	if valueFor(got.Filter(), "message") != message {
		t.Fatalf("message = %#v, want %#v", valueFor(got.Filter(), "message"), message)
	}
}

func TestParseShorthandErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     string
		wantError string
	}{
		{name: "short object ID", input: `{"x": ObjectId("abc")}`, wantError: "24 hexadecimal"},
		{name: "non-hex object ID", input: `{"x": ObjectId("zzzzzzzzzzzzzzzzzzzzzzzz")}`, wantError: "24 hexadecimal"},
		{name: "bad date", input: `{"x": ISODate("yesterday")}`, wantError: "RFC3339"},
		{name: "extra argument", input: `{"x": ObjectId("0123456789abcdef01234567", "x")}`, wantError: "exactly one"},
		{name: "missing close", input: `{"x": ObjectId("0123456789abcdef01234567"}`, wantError: "expected ',' or ')'"},
		{name: "missing open", input: `{"x": ObjectId}`, wantError: "parentheses"},
		{name: "unknown call", input: `{"x": ObjectID("0123456789abcdef01234567")}`, wantError: "unknown constructor"},
		{name: "unterminated argument", input: `{"x": ISODate("2025-01-01T00:00:00Z)}`, wantError: "unterminated"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, fieldErrors := Parse(test.input, `{}`, `{}`, "10")
			if fieldErrors.Filter == nil || !strings.Contains(fieldErrors.Filter.Error(), test.wantError) {
				t.Fatalf("Filter error = %v, want substring %q", fieldErrors.Filter, test.wantError)
			}
			if !strings.HasPrefix(fieldErrors.Filter.Error(), "filter:") {
				t.Fatalf("Filter error does not identify field: %v", fieldErrors.Filter)
			}
		})
	}
}

func TestParseRejectsInvalidDocumentsAndTrailingTokens(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		field string
		input string
	}{
		{name: "filter array", field: "filter", input: `[]`},
		{name: "filter scalar", field: "filter", input: `1`},
		{name: "filter trailing", field: "filter", input: `{} {}`},
		{name: "filter duplicate call trailing", field: "filter", input: `{"x": ObjectId("0123456789abcdef01234567")} ObjectId("abcdefabcdefabcdefabcdef")`},
		{name: "projection array", field: "projection", input: `[]`},
		{name: "sort scalar", field: "sort", input: `true`},
		{name: "sort trailing", field: "sort", input: `{} false`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			filter, projection, sort := `{}`, `{}`, `{}`
			switch test.field {
			case "filter":
				filter = test.input
			case "projection":
				projection = test.input
			case "sort":
				sort = test.input
			}
			_, fieldErrors := Parse(filter, projection, sort, "10")
			var err error
			switch test.field {
			case "filter":
				err = fieldErrors.Filter
			case "projection":
				err = fieldErrors.Projection
			case "sort":
				err = fieldErrors.Sort
			}
			if err == nil {
				t.Fatalf("Parse() unexpectedly accepted %s %q", test.field, test.input)
			}
			if !strings.HasPrefix(err.Error(), test.field+":") {
				t.Fatalf("error does not identify field: %v", err)
			}
		})
	}
}

func TestParseLimitValidation(t *testing.T) {
	t.Parallel()

	for _, input := range []string{"", "0", "201", "-1", "1.5", "0x10", "ten", "1 2"} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			_, fieldErrors := Parse(`{}`, `{}`, `{}`, input)
			if fieldErrors.Limit == nil {
				t.Fatalf("Parse() accepted invalid limit %q", input)
			}
			if !strings.HasPrefix(fieldErrors.Limit.Error(), "limit:") {
				t.Fatalf("error does not identify field: %v", fieldErrors.Limit)
			}
		})
	}

	for _, input := range []string{"1", " 200 "} {
		t.Run("valid "+input, func(t *testing.T) {
			t.Parallel()
			_, fieldErrors := Parse(`{}`, `{}`, `{}`, input)
			if !fieldErrors.Valid() {
				t.Fatalf("Parse() rejected valid limit %q: %+v", input, fieldErrors)
			}
		})
	}
}

func TestParseReportsSimultaneousFieldErrors(t *testing.T) {
	t.Parallel()

	_, fieldErrors := Parse(`{"x": ObjectId("bad")}`, `[]`, `false`, "201")
	if fieldErrors.Valid() {
		t.Fatal("FieldErrors.Valid() = true")
	}
	if fieldErrors.Filter == nil || fieldErrors.Projection == nil || fieldErrors.Sort == nil || fieldErrors.Limit == nil {
		t.Fatalf("Parse() did not report every field independently: %+v", fieldErrors)
	}
}

func FuzzParseShellDoesNotPanic(f *testing.F) {
	for _, seed := range []string{
		`{}`,
		`{"x": ObjectId("0123456789abcdef01234567")}`,
		`{"x": ISODate("2025-01-01T00:00:00Z")}`,
		`{"x": "ObjectId(\"bad\")"}`,
		`ObjectId(`,
		string([]byte{0xff, '(', '"', '\\'}),
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		_, _ = ParseShell(input)
	})
}

func valueFor(document bson.D, key string) any {
	for _, element := range document {
		if element.Key == key {
			return element.Value
		}
	}
	return nil
}
