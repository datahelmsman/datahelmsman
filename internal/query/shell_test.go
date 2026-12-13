package query

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func mustShell(t *testing.T, input string) any {
	t.Helper()
	value, err := ParseShell(input)
	if err != nil {
		t.Fatalf("ParseShell(%q) = %v", input, err)
	}
	return value
}

func TestParseShellValues(t *testing.T) {
	t.Parallel()
	id, _ := bson.ObjectIDFromHex("0123456789abcdef01234567")
	decimal, _ := bson.ParseDecimal128("12.50")
	when := bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))
	uuid := bson.Binary{Subtype: bson.TypeBinaryUUID, Data: []byte{0x12, 0x34, 0x56, 0x78, 0x12, 0x34, 0x12, 0x34, 0x12, 0x34, 0x12, 0x34, 0x56, 0x78, 0x9a, 0xbc}}

	tests := []struct {
		name  string
		input string
		want  any
	}{
		// Cases taken from the mongo-express collection specs.
		{"unquoted key", `{testItem:1}`, bson.D{{Key: "testItem", Value: int32(1)}}},
		{"aggregate pipeline", `[{$match:{testItem:1}}]`, bson.A{bson.D{{Key: "$match", Value: bson.D{{Key: "testItem", Value: int32(1)}}}}}},
		{"empty array", `[]`, bson.A{}},
		{"empty document", `{}`, bson.D{}},
		// Syntax.
		{"quoted and single-quoted keys", `{"a": 1, 'b': 'x'}`, bson.D{{Key: "a", Value: int32(1)}, {Key: "b", Value: "x"}}},
		{"trailing commas and comments", "{a: [1, 2,], // c\n /* d */ b: 2,}", bson.D{{Key: "a", Value: bson.A{int32(1), int32(2)}}, {Key: "b", Value: int32(2)}}},
		{"duplicate keys keep order", `{a:1,a:2}`, bson.D{{Key: "a", Value: int32(1)}, {Key: "a", Value: int32(2)}}},
		{"string escapes", `"a\n\t\"é\x41"`, "a\n\t\"éA"},
		{"surrogate pair", `"😀"`, "😀"},
		{"literals", `[true,false,null,undefined]`, bson.A{true, false, nil, nil}},
		// Numbers.
		{"int32", `-5`, int32(-5)},
		{"int64 when too large", `2147483648`, int64(2147483648)},
		{"double", `1.5e2`, float64(150)},
		{"hex", `0x10`, int32(16)},
		{"infinity", `-Infinity`, math.Inf(-1)},
		// Regex.
		{"regex with flags", `/ab+c/i`, bson.Regex{Pattern: "ab+c", Options: "i"}},
		{"regex slash in class", `/[/]x\//m`, bson.Regex{Pattern: `[/]x\/`, Options: "m"}},
		{"regex drops js flags", `/a/gi`, bson.Regex{Pattern: "a", Options: "i"}},
		{"RegExp()", `RegExp("a.b", "s")`, bson.Regex{Pattern: "a.b", Options: "s"}},
		// Constructors.
		{"ObjectId", `ObjectId("0123456789abcdef01234567")`, id},
		{"new ObjectId", `new ObjectId('0123456789abcdef01234567')`, id},
		{"ISODate", `ISODate("2025-01-02T03:04:05Z")`, when},
		{"Date string", `new Date("2025-01-02T03:04:05Z")`, when},
		{"Date day only", `ISODate("2025-01-02")`, bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC))},
		{"Date millis", `Date(1000)`, bson.DateTime(1000)},
		{"NumberLong string", `NumberLong("9007199254740993")`, int64(9007199254740993)},
		{"NumberLong number", `NumberLong(5)`, int64(5)},
		{"NumberInt", `NumberInt("7")`, int32(7)},
		{"NumberDecimal", `NumberDecimal("12.50")`, decimal},
		{"Decimal128", `Decimal128("12.50")`, decimal},
		{"UUID", `UUID("12345678-1234-1234-1234-123456789abc")`, uuid},
		{"BinData", `BinData(0, "AQID")`, bson.Binary{Subtype: 0, Data: []byte{1, 2, 3}}},
		{"Timestamp", `Timestamp(10, 2)`, bson.Timestamp{T: 10, I: 2}},
		{"MinKey MaxKey", `[MinKey, MaxKey()]`, bson.A{bson.MinKey{}, bson.MaxKey{}}},
		{"nested", `{a:{b:[ObjectId("0123456789abcdef01234567")]}}`, bson.D{{Key: "a", Value: bson.D{{Key: "b", Value: bson.A{id}}}}}},
		// Extended JSON still works.
		{"ext json oid", `{"_id": {"$oid": "0123456789abcdef01234567"}}`, bson.D{{Key: "_id", Value: id}}},
		{"ext json long", `{"n": {"$numberLong": "9007199254740993"}}`, bson.D{{Key: "n", Value: int64(9007199254740993)}}},
		{"operator document is not a wrapper", `{$in: [1]}`, bson.D{{Key: "$in", Value: bson.A{int32(1)}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := mustShell(t, test.input)
			if f, ok := test.want.(float64); ok && math.IsInf(f, 0) {
				if g, ok := got.(float64); !ok || g != f {
					t.Fatalf("got %v, want %v", got, test.want)
				}
				return
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("ParseShell(%q) = %#v, want %#v", test.input, got, test.want)
			}
		})
	}
}

func TestParseShellErrors(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, input, want string }{
		{"empty", ``, "unexpected end"},
		{"unterminated object", `{a:1`, "expected ','"},
		{"missing colon", `{a 1}`, "expected ':'"},
		{"bad key", `{1:2}`, "expected a key"},
		{"unterminated string", `"abc`, "unterminated string"},
		{"newline in string", "\"a\nb\"", "unterminated string"},
		{"unterminated regex", `/abc`, "unterminated regular expression"},
		{"trailing garbage", `{} x`, "after the value"},
		{"bare identifier", `{a: foo}`, "unknown identifier"},
		{"unknown constructor", `{a: foo(1)}`, "unknown constructor"},
		{"bad oid", `ObjectId("abc")`, "24 hexadecimal"},
		{"bad date", `ISODate("yesterday")`, "RFC3339"},
		{"bad long", `NumberLong("1.5")`, "not an integer"},
		{"int out of range", `NumberInt(3000000000)`, "out of range"},
		{"bad uuid", `UUID("zz")`, "not a UUID"},
		{"bad base64", `BinData(0, "***")`, "invalid base64"},
		{"bad escape", `"\q"`, "unknown escape"},
		{"bad ext json", `{"$oid": "xyz"}`, "Extended JSON"},
		{"new without constructor", `new 5`, "after 'new'"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseShell(test.input)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ParseShell(%q) error = %v, want substring %q", test.input, err, test.want)
			}
		})
	}
}

func TestParseShellReportsPosition(t *testing.T) {
	t.Parallel()
	_, err := ParseShell("{\n  a: 1,\n  b: ?\n}")
	var syntax *SyntaxError
	if !errors.As(err, &syntax) || syntax.Line != 3 || syntax.Column != 6 {
		t.Fatalf("error = %#v, want line 3 column 6", err)
	}
}

func TestParseShellNeverExecutesInput(t *testing.T) {
	t.Parallel()
	// Everything that would be code in a JavaScript evaluator must be rejected.
	for _, input := range []string{
		`{a: process.exit()}`,
		`{a: (function(){return 1})()}`,
		`{$where: function() { return true }}`,
		`{a: require("fs")}`,
		`{a: 1+1}`,
		"{a: `x`}",
		`{a: this.b}`,
		`{__proto__: {x: 1}, a: constructor("x")}`,
	} {
		if value, err := ParseShell(input); err == nil {
			t.Errorf("ParseShell(%q) = %#v, want error", input, value)
		}
	}
}

func TestParseShellLimitsNesting(t *testing.T) {
	t.Parallel()
	input := strings.Repeat("[", 50000) + strings.Repeat("]", 50000)
	if _, err := ParseShell(input); err == nil || !strings.Contains(err.Error(), "nesting") {
		t.Fatalf("error = %v, want nesting error", err)
	}
}

func TestParseShellDocumentAndArray(t *testing.T) {
	t.Parallel()
	if _, err := ParseShellDocument(`[]`); err == nil {
		t.Error("ParseShellDocument accepted an array")
	}
	if _, err := ParseShellArray(`{}`); err == nil {
		t.Error("ParseShellArray accepted a document")
	}
	if got, err := ParseShellArray(`[{a:1}]`); err != nil || len(got) != 1 {
		t.Errorf("ParseShellArray = %v, %v", got, err)
	}
}

func TestParseQueryBarAcceptsShellSyntax(t *testing.T) {
	t.Parallel()
	got, fieldErrors := Parse(`{name: /^a/i, n: {$gt: NumberLong(5)}}`, `{name: 1}`, `{n: -1}`, "10")
	if !fieldErrors.Valid() {
		t.Fatalf("Parse() errors = %+v", fieldErrors)
	}
	if len(got.Filter()) != 2 || got.Sort()[0].Value != int32(-1) {
		t.Fatalf("Parse() = %#v", got)
	}
}

func FuzzParseShell(f *testing.F) {
	for _, seed := range []string{`{a:1}`, `[/x/i]`, `ObjectId("0123456789abcdef01234567")`, `"\ud800"`, `{"$oid":1}`, `0x`, `-`, `/[`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) { _, _ = ParseShell(input) })
}
