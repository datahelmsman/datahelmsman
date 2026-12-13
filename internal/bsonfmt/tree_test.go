package bsonfmt

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestTreeDefaultsToExpandedRootAndCollapsedContainers(t *testing.T) {
	t.Parallel()

	raw := mustMarshal(t, bson.D{
		{Key: "name", Value: "root"},
		{Key: "object", Value: bson.D{{Key: "inside", Value: true}}},
		{Key: "array", Value: bson.A{1, 2}},
	})
	tree, err := NewTree(raw)
	if err != nil {
		t.Fatalf("NewTree() error: %v", err)
	}

	rows := visibleRows(t, tree)
	if len(rows) != 4 {
		t.Fatalf("len(VisibleRows()) = %d, want 4", len(rows))
	}
	if !rows[0].Expanded || rows[0].Kind != RowObject {
		t.Errorf("root = %+v, want expanded object", rows[0])
	}
	for _, index := range []int{2, 3} {
		if !rows[index].Expandable || rows[index].Expanded {
			t.Errorf("container row %d = %+v, want expandable and collapsed", index, rows[index])
		}
	}
}

func TestTreeTogglesObjectsAndArraysAndPreservesDescendantState(t *testing.T) {
	t.Parallel()

	tree, err := NewTree(mustMarshal(t, bson.D{{Key: "object", Value: bson.D{
		{Key: "array", Value: bson.A{bson.D{{Key: "value", Value: 1}}}},
	}}}))
	if err != nil {
		t.Fatal(err)
	}
	_ = visibleRows(t, tree)

	for _, path := range []Path{{0}, {0, 0}, {0, 0, 0}} {
		if err := tree.Toggle(path); err != nil {
			t.Fatalf("Toggle(%v): %v", path, err)
		}
		_ = visibleRows(t, tree)
	}
	if got := len(visibleRows(t, tree)); got != 5 {
		t.Fatalf("expanded row count = %d, want 5", got)
	}
	if err := tree.Toggle(Path{0}); err != nil {
		t.Fatal(err)
	}
	if got := len(visibleRows(t, tree)); got != 2 {
		t.Fatalf("collapsed row count = %d, want 2", got)
	}
	if err := tree.Toggle(Path{0}); err != nil {
		t.Fatal(err)
	}
	rows := visibleRows(t, tree)
	if got := len(rows); got != 5 {
		t.Fatalf("re-expanded row count = %d, want preserved descendants and 5 rows", got)
	}
	if !rows[2].Expanded || !rows[3].Expanded {
		t.Errorf("descendant expansion was not preserved: %+v", rows)
	}
}

func TestTreeChunksChildrenThroughCompletion(t *testing.T) {
	t.Parallel()

	document := make(bson.D, 205)
	for index := range document {
		document[index] = bson.E{Key: fmt.Sprintf("field-%03d", index), Value: index}
	}
	tree, err := NewTree(mustMarshal(t, document))
	if err != nil {
		t.Fatal(err)
	}

	assertChunk := func(wantChildren int, wantMore bool) {
		t.Helper()
		rows := visibleRows(t, tree)
		wantRows := 1 + wantChildren
		if wantMore {
			wantRows++
		}
		if len(rows) != wantRows {
			t.Fatalf("len(rows) = %d, want %d", len(rows), wantRows)
		}
		if got := rows[len(rows)-1].Kind == RowShowMore; got != wantMore {
			t.Fatalf("last row ShowMore = %t, want %t", got, wantMore)
		}
	}
	assertChunk(100, true)
	rows := visibleRows(t, tree)
	if got := rows[len(rows)-1].Label; got != "Show more…" {
		t.Fatalf("ShowMore label = %q, want %q", got, "Show more…")
	}
	if err := tree.RevealNext(nil); err != nil {
		t.Fatal(err)
	}
	assertChunk(200, true)
	if err := tree.RevealNext(nil); err != nil {
		t.Fatal(err)
	}
	assertChunk(205, false)
	if err := tree.RevealNext(nil); err == nil {
		t.Fatal("RevealNext() after completion error = nil")
	}
}

func TestTreePreservesFieldOrderAndUsesIndexPaths(t *testing.T) {
	t.Parallel()

	tree, err := NewTree(mustMarshal(t, bson.D{
		{Key: "z", Value: 1},
		{Key: "a.b", Value: 2},
		{Key: "a", Value: bson.D{{Key: "b", Value: 3}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	rows := visibleRows(t, tree)
	if got := []string{rows[1].Key, rows[2].Key, rows[3].Key}; !reflect.DeepEqual(got, []string{"z", "a.b", "a"}) {
		t.Errorf("field order = %v", got)
	}
	if !reflect.DeepEqual(rows[2].Path, Path{1}) || !reflect.DeepEqual(rows[3].Path, Path{2}) {
		t.Errorf("top-level paths = %v, %v", rows[2].Path, rows[3].Path)
	}
	if err := tree.Toggle(Path{2}); err != nil {
		t.Fatal(err)
	}
	rows = visibleRows(t, tree)
	if !reflect.DeepEqual(rows[4].Path, Path{2, 0}) || rows[4].Key != "b" {
		t.Errorf("nested dotted-name path row = %+v", rows[4])
	}
}

func TestTreeSelectionPathHelpers(t *testing.T) {
	t.Parallel()

	tree, err := NewTree(mustMarshal(t, bson.D{{Key: "object", Value: bson.D{{Key: "x", Value: 1}}}}))
	if err != nil {
		t.Fatal(err)
	}
	_ = visibleRows(t, tree)
	child, ok, err := tree.FirstChildPath(Path{0})
	if err != nil || !ok || !reflect.DeepEqual(child, Path{0, 0}) {
		t.Fatalf("FirstChildPath() = %v, %t, %v", child, ok, err)
	}
	parent, ok := ParentPath(child)
	if !ok || !reflect.DeepEqual(parent, Path{0}) {
		t.Fatalf("ParentPath() = %v, %t", parent, ok)
	}
	if _, ok := ParentPath(nil); ok {
		t.Fatal("ParentPath(root) has a parent")
	}
}

func TestTreeReportsMalformedBSON(t *testing.T) {
	t.Parallel()

	if _, err := NewTree(bson.Raw{1, 2, 3}); err == nil {
		t.Fatal("NewTree(short BSON) error = nil")
	}

	raw := mustMarshal(t, bson.D{{Key: "text", Value: "abc"}})
	// The string length follows the document length, type byte, and cstring key.
	corrupt := append(bson.Raw(nil), raw...)
	corrupt[10] = 0x7f
	tree, err := NewTree(corrupt)
	if err != nil {
		t.Fatalf("NewTree() envelope error = %v; want lazy element error", err)
	}
	if _, err := tree.VisibleRows(); err == nil || !strings.Contains(err.Error(), "read BSON child") {
		t.Fatalf("VisibleRows() error = %v, want explicit malformed child error", err)
	}
}

func TestTreeRejectsSemanticScalarMalformations(t *testing.T) {
	t.Parallel()

	oldBinary := make([]byte, 12)
	binary.LittleEndian.PutUint32(oldBinary, 7) // subtype byte, nested length, and three data bytes
	oldBinary[4] = 0x02
	binary.LittleEndian.PutUint32(oldBinary[5:], 2) // inconsistent with the three data bytes
	copy(oldBinary[9:], []byte{1, 2, 3})

	tests := []struct {
		name      string
		valueType bson.Type
		value     []byte
	}{
		{name: "boolean byte 0x02", valueType: bson.TypeBoolean, value: []byte{0x02}},
		{name: "old binary nested length mismatch", valueType: bson.TypeBinary, value: oldBinary},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			tree, err := NewTree(rawDocument(rawElement(test.valueType, "value", test.value)))
			if err != nil {
				t.Fatalf("NewTree() error: %v", err)
			}
			if _, err := tree.VisibleRows(); err == nil {
				t.Fatal("VisibleRows() error = nil, want semantic validation error")
			}
		})
	}
}

func TestTreeCodeWithScopeExpandsScopeFields(t *testing.T) {
	t.Parallel()

	tree, err := NewTree(mustMarshal(t, bson.D{{
		Key: "function",
		Value: bson.CodeWithScope{
			Code:  bson.JavaScript("return x"),
			Scope: bson.D{{Key: "x", Value: int32(7)}, {Key: "nested", Value: bson.D{{Key: "ok", Value: true}}}},
		},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	rows := visibleRows(t, tree)
	if len(rows) != 2 || rows[1].Kind != RowObject || !rows[1].Expandable || rows[1].Expanded {
		t.Fatalf("collapsed CodeWithScope rows = %+v", rows)
	}
	if rows[1].Label != `CodeWithScope("return x", Object)` {
		t.Errorf("CodeWithScope label = %q", rows[1].Label)
	}
	if err := tree.Toggle(Path{0}); err != nil {
		t.Fatal(err)
	}
	rows = visibleRows(t, tree)
	if len(rows) != 4 {
		t.Fatalf("expanded row count = %d, want 4", len(rows))
	}
	if rows[2].Key != "x" || rows[2].Label != "7" || !reflect.DeepEqual(rows[2].Path, Path{0, 0}) {
		t.Errorf("first scope field = %+v", rows[2])
	}
	if rows[3].Key != "nested" || rows[3].Kind != RowObject || !reflect.DeepEqual(rows[3].Path, Path{0, 1}) {
		t.Errorf("second scope field = %+v", rows[3])
	}
}

func TestTreeCodeWithScopeMalformedChildErrorsOnlyWhenExpanded(t *testing.T) {
	t.Parallel()

	// The scope and CodeWithScope envelopes are correctly sized, while the
	// scope's string element has a non-null final byte.
	badString := []byte{2, 0, 0, 0, 'x', 'x'}
	scope := rawDocument(rawElement(bson.TypeString, "bad", badString))
	value := rawCodeWithScope("return bad", scope)
	tree, err := NewTree(rawDocument(rawElement(bson.TypeCodeWithScope, "function", value)))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := tree.VisibleRows()
	if err != nil {
		t.Fatalf("VisibleRows() while scope collapsed: %v", err)
	}
	if len(rows) != 2 || !rows[1].Expandable || rows[1].Expanded {
		t.Fatalf("collapsed CodeWithScope rows = %+v", rows)
	}
	if err := tree.Toggle(Path{0}); err != nil {
		t.Fatalf("Toggle(CodeWithScope): %v", err)
	}
	if _, err := tree.VisibleRows(); err == nil || !strings.Contains(err.Error(), "/0/0") {
		t.Fatalf("VisibleRows() expanded error = %v, want malformed child path /0/0", err)
	}
}

func TestTreeScalarLabels(t *testing.T) {
	t.Parallel()

	objectID := bson.NewObjectID()
	decimal, err := bson.ParseDecimal128("1234.50")
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2025, time.January, 2, 3, 4, 5, 6000000, time.FixedZone("offset", -7*60*60))
	tree, err := NewTree(mustMarshal(t, bson.D{
		{Key: "string", Value: "quoted"},
		{Key: "bool", Value: true},
		{Key: "int32", Value: int32(-2)},
		{Key: "int64", Value: int64(3)},
		{Key: "double", Value: 1.25},
		{Key: "null", Value: nil},
		{Key: "id", Value: objectID},
		{Key: "date", Value: when},
		{Key: "decimal", Value: decimal},
		{Key: "regex", Value: bson.Regex{Pattern: "^a", Options: "im"}},
		{Key: "timestamp", Value: bson.Timestamp{T: 12, I: 4}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	rows := visibleRows(t, tree)
	got := make(map[string]string)
	for _, row := range rows[1:] {
		got[row.Key] = row.Label
	}
	want := map[string]string{
		"string": `"quoted"`, "bool": "true", "int32": "-2", "int64": "3", "double": "1.25", "null": "null",
		"id": `ObjectId("` + objectID.Hex() + `")`, "date": `ISODate("2025-01-02T10:04:05.006Z")`,
		"decimal": `NumberDecimal("1234.50")`, "regex": `Regex("^a", "im")`, "timestamp": "Timestamp(t=12, i=4)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("labels = %#v, want %#v", got, want)
	}
}

func TestTreeMalformedVariableLayoutsReturnErrorsWithoutPanics(t *testing.T) {
	t.Parallel()

	lengthString := func(text string, terminated bool) []byte {
		value := make([]byte, 4, 5+len(text))
		binary.LittleEndian.PutUint32(value, uint32(len(text)+1))
		value = append(value, text...)
		if terminated {
			value = append(value, 0)
		} else {
			value = append(value, 'x')
		}
		return value
	}
	badCodeWithScope := func(codeTerminator byte, scope []byte) []byte {
		value := make([]byte, 8)
		binary.LittleEndian.PutUint32(value[4:], 2)
		value = append(value, 'x', codeTerminator)
		value = append(value, scope...)
		binary.LittleEndian.PutUint32(value, uint32(len(value)))
		return value
	}

	tests := []struct {
		name      string
		valueType bson.Type
		value     []byte
	}{
		{name: "string terminator", valueType: bson.TypeString, value: lengthString("abc", false)},
		{name: "binary length", valueType: bson.TypeBinary, value: []byte{10, 0, 0, 0, 0, 1}},
		{name: "regex pattern terminator", valueType: bson.TypeRegex, value: []byte("pattern")},
		{name: "regex options terminator", valueType: bson.TypeRegex, value: []byte("pattern\x00options")},
		{name: "javascript terminator", valueType: bson.TypeJavaScript, value: lengthString("code", false)},
		{name: "symbol terminator", valueType: bson.TypeSymbol, value: lengthString("symbol", false)},
		{name: "dbpointer namespace terminator", valueType: bson.TypeDBPointer, value: append(lengthString("namespace", false), make([]byte, 12)...)},
		{name: "code with scope code terminator", valueType: bson.TypeCodeWithScope, value: badCodeWithScope('x', []byte{5, 0, 0, 0, 0})},
		{name: "code with scope invalid scope", valueType: bson.TypeCodeWithScope, value: badCodeWithScope(0, []byte{0, 0, 0, 0, 0})},
		{name: "zero length document", valueType: bson.TypeEmbeddedDocument, value: []byte{0, 0, 0, 0}},
		{name: "truncated document", valueType: bson.TypeEmbeddedDocument, value: []byte{10, 0, 0, 0, 0}},
		{name: "zero length array", valueType: bson.TypeArray, value: []byte{0, 0, 0, 0}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("tree traversal panicked: %v", recovered)
				}
			}()
			tree, err := NewTree(rawDocument(rawElement(test.valueType, "value", test.value)))
			if err != nil {
				t.Fatalf("NewTree() envelope error: %v", err)
			}
			if _, err := tree.VisibleRows(); err == nil {
				t.Fatal("VisibleRows() error = nil, want malformed value error")
			}
		})
	}
}

func TestTreeInvalidArrayKeysReturnErrorsWithoutPanics(t *testing.T) {
	t.Parallel()

	intValue := make([]byte, 4)
	tests := []struct {
		name     string
		elements [][]byte
	}{
		{name: "first key is not zero", elements: [][]byte{rawElement(bson.TypeInt32, "1", intValue)}},
		{name: "out of order key", elements: [][]byte{rawElement(bson.TypeInt32, "0", intValue), rawElement(bson.TypeInt32, "2", intValue)}},
		{name: "non-decimal key", elements: [][]byte{rawElement(bson.TypeInt32, "zero", intValue)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("array traversal panicked: %v", recovered)
				}
			}()
			array := rawDocument(test.elements...)
			tree, err := NewTree(rawDocument(rawElement(bson.TypeArray, "array", array)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tree.VisibleRows(); err != nil {
				t.Fatalf("load array row: %v", err)
			}
			if err := tree.Toggle(Path{0}); err != nil {
				t.Fatal(err)
			}
			if _, err := tree.VisibleRows(); err == nil || !strings.Contains(err.Error(), "array key") {
				t.Fatalf("VisibleRows() error = %v, want array key error", err)
			}
		})
	}
}

func TestTreeVariableLabelsAndKeysAreBounded(t *testing.T) {
	t.Parallel()

	large := strings.Repeat("abcdefgh", 10_000)
	objectID := bson.NewObjectID()
	tests := []struct {
		name  string
		value any
	}{
		{name: "string", value: large},
		{name: "regex", value: bson.Regex{Pattern: large, Options: large}},
		{name: "javascript", value: bson.JavaScript(large)},
		{name: "symbol", value: bson.Symbol(large)},
		{name: "dbpointer", value: bson.DBPointer{DB: large, Pointer: objectID}},
		{name: "code with scope", value: bson.CodeWithScope{Code: bson.JavaScript(large), Scope: bson.D{{Key: "x", Value: 1}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			tree, err := NewTree(mustMarshal(t, bson.D{{Key: "value", Value: test.value}}))
			if err != nil {
				t.Fatal(err)
			}
			label := visibleRows(t, tree)[1].Label
			if len(label) > 512 {
				t.Errorf("label length = %d, want at most 512: %q", len(label), label)
			}
			if !strings.Contains(label, "truncated") || !strings.Contains(label, fmt.Sprintf("%d bytes", len(large))) {
				t.Errorf("label has no explicit original-size truncation marker: %q", label)
			}
		})
	}

	hugeKey := strings.Repeat("key", 30_000)
	tree, err := NewTree(mustMarshal(t, bson.D{{Key: hugeKey, Value: 1}}))
	if err != nil {
		t.Fatal(err)
	}
	key := visibleRows(t, tree)[1].Key
	if len(key) > 256 || !strings.Contains(key, "truncated") || !strings.Contains(key, fmt.Sprintf("%d bytes", len(hugeKey))) {
		t.Errorf("bounded key = %q (length %d)", key, len(key))
	}
}

func TestFallbackLabelIsBounded(t *testing.T) {
	t.Parallel()

	label, err := valueLabel(bson.RawValue{Type: bson.Type(0x42), Value: bytes.Repeat([]byte{0xab}, 100_000)})
	if err != nil {
		t.Fatal(err)
	}
	if len(label) > 256 || !strings.Contains(label, "truncated") || !strings.Contains(label, "100000 bytes") {
		t.Errorf("fallback label = %q (length %d)", label, len(label))
	}
}

func TestTreeBinaryLabelHasBoundedPreview(t *testing.T) {
	t.Parallel()

	data := bytes.Repeat([]byte("0123456789"), 1000)
	tree, err := NewTree(mustMarshal(t, bson.D{{Key: "binary", Value: bson.Binary{Subtype: 0x80, Data: data}}}))
	if err != nil {
		t.Fatal(err)
	}
	label := visibleRows(t, tree)[1].Label
	preview := base64.StdEncoding.EncodeToString(data[:binaryPreviewSize])
	if !strings.Contains(label, "subtype=0x80") || !strings.Contains(label, "size=10000") || !strings.Contains(label, preview+"…") {
		t.Errorf("binary label = %q", label)
	}
	if len(label) > 128 {
		t.Errorf("binary label length = %d, want bounded", len(label))
	}
}

func TestTreeManyFieldsOnlyExposesFirstChunk(t *testing.T) {
	t.Parallel()

	tree, err := NewTree(manyFieldRaw(t, 100_000))
	if err != nil {
		t.Fatal(err)
	}
	rows := visibleRows(t, tree)
	if len(rows) != DefaultChunkSize+2 || rows[len(rows)-1].Kind != RowShowMore {
		t.Fatalf("many-field rows = %d with last kind %d", len(rows), rows[len(rows)-1].Kind)
	}
	if rows[DefaultChunkSize].Key != "field-000099" {
		t.Errorf("last visible key = %q", rows[DefaultChunkSize].Key)
	}
}

func TestTreeLargeContainerCursorProgressesSequentially(t *testing.T) {
	t.Parallel()

	const count = 10_000
	tree, err := NewTree(manyFieldRaw(t, count))
	if err != nil {
		t.Fatal(err)
	}
	_ = visibleRows(t, tree)
	state := tree.containers[""]
	if !state.initialized || len(state.children) != DefaultChunkSize+1 {
		t.Fatalf("initial cursor state: initialized=%t, children=%d", state.initialized, len(state.children))
	}

	previousRemaining := len(state.remaining)
	previousChildren := len(state.children)
	for !state.complete {
		err := tree.RevealNext(nil)
		if err != nil && !state.complete {
			t.Fatalf("RevealNext() after %d children: %v", previousChildren, err)
		}
		if len(state.remaining) > previousRemaining {
			t.Fatalf("cursor moved backward: remaining grew from %d to %d", previousRemaining, len(state.remaining))
		}
		if loaded := len(state.children) - previousChildren; loaded < 0 || loaded > DefaultChunkSize {
			t.Fatalf("one reveal loaded %d children, want 0..%d", loaded, DefaultChunkSize)
		}
		previousRemaining = len(state.remaining)
		previousChildren = len(state.children)
	}

	// The final flatten performs the one-child lookahead that marks the cursor
	// complete without reparsing any cached element.
	rows := visibleRows(t, tree)
	if len(rows) != count+1 || !state.complete || len(state.remaining) != 0 || len(state.children) != count {
		t.Fatalf("completed cursor: rows=%d, complete=%t, remaining=%d, children=%d", len(rows), state.complete, len(state.remaining), len(state.children))
	}
}

func BenchmarkTreeVisibleRowsManyFields(b *testing.B) {
	raw := manyFieldRaw(b, 100_000)
	b.ResetTimer()
	for range b.N {
		tree, err := NewTree(raw)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := tree.VisibleRows(); err != nil {
			b.Fatal(err)
		}
	}
}

func visibleRows(t testing.TB, tree *Tree) []Row {
	t.Helper()
	rows, err := tree.VisibleRows()
	if err != nil {
		t.Fatalf("VisibleRows() error: %v", err)
	}
	return rows
}

func mustMarshal(t testing.TB, value any) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(value)
	if err != nil {
		t.Fatalf("bson.Marshal(): %v", err)
	}
	return raw
}

func rawElement(valueType bson.Type, key string, value []byte) []byte {
	element := make([]byte, 0, 2+len(key)+len(value))
	element = append(element, byte(valueType))
	element = append(element, key...)
	element = append(element, 0)
	return append(element, value...)
}

func rawCodeWithScope(code string, scope bson.Raw) []byte {
	codeLength := len(code) + 1
	value := make([]byte, 8, 8+codeLength+len(scope))
	binary.LittleEndian.PutUint32(value[4:], uint32(codeLength))
	value = append(value, code...)
	value = append(value, 0)
	value = append(value, scope...)
	binary.LittleEndian.PutUint32(value, uint32(len(value)))
	return value
}

func rawDocument(elements ...[]byte) bson.Raw {
	length := 5
	for _, element := range elements {
		length += len(element)
	}
	document := make([]byte, 4, length)
	binary.LittleEndian.PutUint32(document, uint32(length))
	for _, element := range elements {
		document = append(document, element...)
	}
	return append(document, 0)
}

func manyFieldRaw(t testing.TB, count int) bson.Raw {
	t.Helper()
	document := make(bson.D, count)
	for index := range document {
		document[index] = bson.E{Key: fmt.Sprintf("field-%06d", index), Value: index}
	}
	return mustMarshal(t, document)
}

func TestRowSyntaxKinds(t *testing.T) {
	t.Parallel()

	raw, err := bson.Marshal(bson.D{
		{Key: "text", Value: "hello"},
		{Key: "count", Value: int32(7)},
		{Key: "ratio", Value: 1.5},
		{Key: "active", Value: true},
		{Key: "missing", Value: nil},
		{Key: "identifier", Value: bson.NewObjectIDFromTimestamp(time.Unix(0, 0))},
		{Key: "nested", Value: (bson.D{{Key: "inner", Value: "x"}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := NewTree(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := tree.VisibleRows()
	if err != nil {
		t.Fatal(err)
	}

	byKey := make(map[string]SyntaxKind, len(rows))
	for _, row := range rows {
		if row.Kind == RowScalar {
			byKey[row.Key] = row.Syntax
		}
	}
	want := map[string]SyntaxKind{
		"text":       SyntaxString,
		"count":      SyntaxNumber,
		"ratio":      SyntaxNumber,
		"active":     SyntaxBool,
		"missing":    SyntaxNull,
		"identifier": SyntaxType,
	}
	for key, kind := range want {
		if byKey[key] != kind {
			t.Fatalf("%s syntax = %v, want %v", key, byKey[key], kind)
		}
	}
}
