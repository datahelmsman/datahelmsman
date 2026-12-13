package service

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func mustRaw(t *testing.T, value any) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// fixtures cover the types the handover names plus the awkward ones.
func fixtures(t *testing.T) map[string]bson.Raw {
	t.Helper()
	id, _ := bson.ObjectIDFromHex("0123456789abcdef01234567")
	decimal, _ := bson.ParseDecimal128("12.50")
	huge, _ := bson.ParseDecimal128("1E+6144")
	return map[string]bson.Raw{
		"core types": mustRaw(t, bson.D{
			{Key: "_id", Value: id},
			{Key: "i32", Value: int32(7)},
			{Key: "i64small", Value: int64(7)},
			{Key: "i64big", Value: int64(9007199254740993)},
			{Key: "double", Value: float64(7)},
			{Key: "doubleFrac", Value: 0.1},
			{Key: "decimal", Value: decimal},
			{Key: "date", Value: bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 3, 4, 5, 6_000_000, time.UTC))},
			{Key: "nested", Value: bson.A{int32(1), bson.A{int64(2), bson.D{{Key: "z", Value: int32(1)}, {Key: "a", Value: int32(2)}}}, "s"}},
			{Key: "null", Value: nil},
			{Key: "bool", Value: true},
			{Key: "str", Value: "quote \" backslash \\ newline \n tab \t unicode é😀 <html> & "},
		}),
		"field order is kept": mustRaw(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "z", Value: int32(1)}, {Key: "a", Value: int32(2)}, {Key: "m", Value: int32(3)}}),
		"special doubles": mustRaw(t, bson.D{
			{Key: "_id", Value: int32(1)}, {Key: "nan", Value: math.NaN()}, {Key: "inf", Value: math.Inf(1)},
			{Key: "ninf", Value: math.Inf(-1)}, {Key: "negzero", Value: math.Copysign(0, -1)}, {Key: "big", Value: 1e300}, {Key: "tiny", Value: 5e-324},
		}),
		"binary regex timestamp keys": mustRaw(t, bson.D{
			{Key: "_id", Value: bson.Binary{Subtype: bson.TypeBinaryUUID, Data: []byte("0123456789abcdef")}},
			{Key: "bin", Value: bson.Binary{Subtype: 0, Data: []byte{0, 1, 2, 255}}},
			{Key: "binUser", Value: bson.Binary{Subtype: 0x80, Data: []byte{}}},
			{Key: "re", Value: bson.Regex{Pattern: "^a.b$", Options: "im"}},
			{Key: "reSlash", Value: bson.Regex{Pattern: "a/b\nc", Options: "i"}},
			{Key: "ts", Value: bson.Timestamp{T: 5, I: 9}},
			{Key: "min", Value: bson.MinKey{}}, {Key: "max", Value: bson.MaxKey{}},
			{Key: "weird key", Value: int32(1)}, {Key: "a.b", Value: int32(2)}, {Key: "", Value: int32(3)}, {Key: "$set", Value: int32(4)},
			{Key: "emptyDoc", Value: bson.D{}}, {Key: "emptyArr", Value: bson.A{}},
			{Key: "decHuge", Value: huge},
		}),
		// Not expressible in shell syntax or not reproduced by it: must fall back
		// to Extended JSON instead of changing the document.
		"deprecated types":   mustRaw(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "sym", Value: bson.Symbol("s")}, {Key: "js", Value: bson.JavaScript("x")}, {Key: "undef", Value: bson.Undefined{}}}),
		"regex with l flag":  mustRaw(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "re", Value: bson.Regex{Pattern: "a", Options: "il"}}}),
		"date out of range":  mustRaw(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "d", Value: bson.DateTime(math.MaxInt64)}}),
		"wrapper-like field": mustRaw(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "x", Value: bson.D{{Key: "$oid", Value: "not an id"}}}}),
	}
}

func TestEditTextRoundTripsEveryFixtureByteForByte(t *testing.T) {
	t.Parallel()
	for name, document := range fixtures(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text, format, err := EditText(document)
			if name == "wrapper-like field" {
				if !errors.Is(err, ErrNotEditable) || format != "" || text == "" {
					t.Fatalf("EditText() = %q, %q, %v; want read-only text and ErrNotEditable", text, format, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("EditText() = %v", err)
			}
			back, err := ParseEdit(text, format)
			if err != nil {
				t.Fatalf("ParseEdit(%s) = %v\n%s", format, err, text)
			}
			if !bytes.Equal(back, document) {
				t.Fatalf("round trip through %s changed the document\ntext:\n%s\nbefore: %v\nafter:  %v", format, text, document, back)
			}
		})
	}
}

func TestEditTextPrefersShellSyntaxWhenExact(t *testing.T) {
	t.Parallel()
	all := fixtures(t)
	for _, name := range []string{"core types", "field order is kept", "special doubles", "binary regex timestamp keys"} {
		if _, format, err := EditText(all[name]); err != nil || format != FormatShell {
			t.Errorf("%s: format = %q, %v; want shell", name, format, err)
		}
	}
	for _, name := range []string{"deprecated types", "regex with l flag", "date out of range"} {
		if _, format, err := EditText(all[name]); err != nil || format != FormatEJSON {
			t.Errorf("%s: format = %q, %v; want ejson fallback", name, format, err)
		}
	}
}

func TestEditTextShowsTypesVisibly(t *testing.T) {
	t.Parallel()
	text, _, err := EditText(fixtures(t)["core types"])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`_id: ObjectId("0123456789abcdef01234567")`, "i32: 7,", "i64small: NumberLong(7)", "double: 7.0", `decimal: NumberDecimal("12.50")`, `date: ISODate("2025-01-02T03:04:05.006Z")`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}

func TestParseEditErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ text, format string }{
		{"", FormatShell}, {"   ", FormatShell}, {"{a:", FormatShell}, {"[1]", FormatShell}, {"{a: require('x')}", FormatShell},
		{"{", FormatEJSON}, {"{}", "yaml"},
	} {
		if _, err := ParseEdit(test.text, test.format); !errors.Is(err, ErrBadDocument) {
			t.Errorf("ParseEdit(%q, %q) error = %v, want ErrBadDocument", test.text, test.format, err)
		}
	}
}

func TestWithIDKeepsOrRestoresTheStoredID(t *testing.T) {
	t.Parallel()
	original := mustRaw(t, bson.D{{Key: "_id", Value: int64(5)}, {Key: "a", Value: int32(1)}})

	same := mustRaw(t, bson.D{{Key: "_id", Value: int64(5)}, {Key: "a", Value: int32(2)}})
	if got, err := withID(same, original); err != nil || !bytes.Equal(got, same) {
		t.Fatalf("same id = %v, %v", got, err)
	}
	missing := mustRaw(t, bson.D{{Key: "b", Value: "x"}})
	got, err := withID(missing, original)
	if err != nil || !bytes.Equal(got, mustRaw(t, bson.D{{Key: "_id", Value: int64(5)}, {Key: "b", Value: "x"}})) {
		t.Fatalf("restored = %v, %v", got, err)
	}
	for _, other := range []bson.D{{{Key: "_id", Value: int32(5)}}, {{Key: "_id", Value: int64(6)}}} {
		if _, err := withID(mustRaw(t, other), original); !errors.Is(err, ErrBadDocument) {
			t.Errorf("changed _id %v error = %v", other, err)
		}
	}
}

func TestDocumentIDRoundTrip(t *testing.T) {
	t.Parallel()
	oid, _ := bson.ObjectIDFromHex("0123456789abcdef01234567")
	for _, id := range []any{oid, int32(1), int64(-1), "text with / slash", bson.Binary{Subtype: bson.TypeBinaryUUID, Data: []byte("0123456789abcdef")}, 1.5, bson.D{{Key: "a", Value: int32(1)}}} {
		document := mustRaw(t, bson.D{{Key: "_id", Value: id}})
		text, err := DocumentID(document)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := ParseDocumentID(text)
		if err != nil {
			t.Fatalf("ParseDocumentID(%q) = %v", text, err)
		}
		if want := document.Lookup("_id"); parsed.Type != want.Type || !bytes.Equal(parsed.Value, want.Value) {
			t.Errorf("id %v: %q parsed to %v, want %v", id, text, parsed, want)
		}
	}
	for text, want := range map[string]bson.Type{"0123456789abcdef01234567": bson.TypeObjectID, `"abc"`: bson.TypeString, "5": bson.TypeInt32, `ObjectId("0123456789abcdef01234567")`: bson.TypeObjectID} {
		if got, err := ParseDocumentID(text); err != nil || got.Type != want {
			t.Errorf("ParseDocumentID(%q) = %v, %v; want type %s", text, got, err, want)
		}
	}
	if _, err := ParseDocumentID("{a:"); !errors.Is(err, ErrBadDocument) {
		t.Errorf("bad id error = %v", err)
	}
}
