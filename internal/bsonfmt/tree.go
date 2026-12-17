package bsonfmt

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/x/bsonx/bsoncore"
)

const (
	// DefaultChunkSize is the maximum number of new children exposed by one
	// chunk of a container.
	DefaultChunkSize  = 100
	binaryPreviewSize = 24
	textPreviewSize   = 48
	keyPreviewSize    = 64
)

// Path identifies a BSON value by its zero-based indexes at each level. The
// empty path identifies the root document. Indexes, rather than field names,
// keep paths unambiguous when keys contain dots or are duplicated.
type Path []uint

// RowKind describes the presentation role of a visible row.
type RowKind uint8

const (
	RowScalar RowKind = iota
	RowObject
	RowArray
	RowShowMore
)

// Row is one flattened, visible tree row. Parent is absent only for the root.
// A ShowMore row uses the path of the container whose next chunk it reveals.
// SyntaxKind classifies a scalar row's value for syntax highlighting.
type SyntaxKind uint8

const (
	// SyntaxNone is used for containers and structural rows.
	SyntaxNone SyntaxKind = iota
	SyntaxString
	SyntaxNumber
	SyntaxBool
	SyntaxNull
	// SyntaxType marks BSON type wrappers such as ObjectId("…").
	SyntaxType
)

type Row struct {
	Path       Path
	Parent     Path
	HasParent  bool
	Depth      int
	Key        string
	Label      string
	Kind       RowKind
	Syntax     SyntaxKind
	Expandable bool
	Expanded   bool
}

// syntaxKindOf classifies a scalar BSON value by its type.
func syntaxKindOf(value bson.RawValue) SyntaxKind {
	switch value.Type {
	case bson.TypeString:
		return SyntaxString
	case bson.TypeDouble, bson.TypeInt32, bson.TypeInt64, bson.TypeDecimal128:
		return SyntaxNumber
	case bson.TypeBoolean:
		return SyntaxBool
	case bson.TypeNull, bson.TypeUndefined:
		return SyntaxNull
	default:
		// ObjectID, dates, timestamps, binary, regex, and code render as
		// recognizable type hints.
		return SyntaxType
	}
}

// maxTreeDepth bounds how deep the tree view descends; MongoDB allows 100.
const maxTreeDepth = 100

type child struct {
	key   string
	value bson.RawValue
}

type containerState struct {
	value       bson.RawValue
	children    []child
	remaining   []byte
	isArray     bool
	initialized bool
	complete    bool
}

// Tree is a lazy presentation model for one BSON document. It is not safe for
// concurrent mutation. Expansion and chunk state belong to the Tree and child
// expansion is retained when an ancestor is collapsed.
type Tree struct {
	raw        bson.Raw
	expanded   map[string]bool
	limits     map[string]int
	values     map[string]bson.RawValue
	containers map[string]*containerState
}

// NewTree constructs a tree whose root is expanded. It checks the document
// envelope immediately; malformed elements are returned explicitly when their
// containing chunk is traversed, avoiding a full eager document scan.
func NewTree(document bson.Raw) (*Tree, error) {
	if err := validateDocumentEnvelope(document); err != nil {
		return nil, fmt.Errorf("construct BSON tree: %w", err)
	}

	t := &Tree{
		raw:        document,
		expanded:   map[string]bool{"": true},
		limits:     map[string]int{"": DefaultChunkSize},
		values:     make(map[string]bson.RawValue),
		containers: make(map[string]*containerState),
	}
	t.containers[""] = &containerState{}
	return t, nil
}

// VisibleRows returns a depth-first flattening of the currently visible tree.
func (t *Tree) VisibleRows() ([]Row, error) {
	rows := []Row{{
		Path:       Path{},
		Depth:      0,
		Label:      "Object",
		Kind:       RowObject,
		Expandable: true,
		Expanded:   t.expanded[""],
	}}
	if !t.expanded[""] {
		return rows, nil
	}
	if err := t.appendChildren(&rows, nil, 1); err != nil {
		return nil, err
	}
	return rows, nil
}

// Toggle changes the expansion state of the container at path.
func (t *Tree) Toggle(path Path) error {
	if _, err := t.container(path); err != nil {
		return err
	}
	key := pathKey(path)
	t.expanded[key] = !t.expanded[key]
	if _, ok := t.limits[key]; !ok {
		t.limits[key] = DefaultChunkSize
	}
	return nil
}

// RevealNext exposes the next chunk of children for path. It returns an error
// when the row is not an expanded container or has no hidden children.
func (t *Tree) RevealNext(path Path) error {
	key := pathKey(path)
	if !t.expanded[key] {
		return fmt.Errorf("reveal children at %s: container is collapsed", displayPath(path))
	}
	state, err := t.container(path)
	if err != nil {
		return err
	}
	limit := t.limit(key)
	if err := t.loadChildren(path, state, limit+1); err != nil {
		return err
	}
	if len(state.children) <= limit && state.complete {
		return fmt.Errorf("reveal children at %s: no more children", displayPath(path))
	}
	t.limits[key] = limit + DefaultChunkSize
	return nil
}

// ParentPath returns the parent of path. The root has no parent.
func ParentPath(path Path) (Path, bool) {
	if len(path) == 0 {
		return nil, false
	}
	return clonePath(path[:len(path)-1]), true
}

// FirstChildPath returns the first child of a container, if present. It reads
// at most one previously-unread child.
func (t *Tree) FirstChildPath(path Path) (Path, bool, error) {
	state, err := t.container(path)
	if err != nil {
		return nil, false, err
	}
	if err := t.loadChildren(path, state, 1); err != nil {
		return nil, false, err
	}
	if len(state.children) == 0 {
		return nil, false, nil
	}
	return appendPath(path, 0), true, nil
}

// RowAt describes the value at path without changing visibility. Reading a
// child loads at most one previously-unread element. The empty path
// describes the root.
func (t *Tree) RowAt(path Path) (Row, bool, error) {
	if len(path) == 0 {
		return Row{
			Path:       Path{},
			Depth:      0,
			Label:      "Object",
			Kind:       RowObject,
			Expandable: true,
			Expanded:   t.expanded[""],
		}, true, nil
	}
	parent := clonePath(path[:len(path)-1])
	index := path[len(path)-1]
	state, err := t.container(parent)
	if err != nil {
		return Row{}, false, err
	}
	if err := t.loadChildren(parent, state, int(index)+1); err != nil {
		return Row{}, false, err
	}
	if uint(len(state.children)) <= index {
		return Row{}, false, nil
	}
	item := state.children[index]
	label, err := valueLabel(item.value)
	if err != nil {
		return Row{}, false, fmt.Errorf("format BSON value at %s: %w", displayPath(path), err)
	}
	kind := kindOf(item.value.Type)
	syntax := SyntaxNone
	if kind == RowScalar {
		syntax = syntaxKindOf(item.value)
	}
	return Row{
		Path:       clonePath(path),
		Parent:     parent,
		HasParent:  true,
		Depth:      len(path),
		Key:        item.key,
		Label:      label,
		Kind:       kind,
		Syntax:     syntax,
		Expandable: kind == RowObject || kind == RowArray,
		Expanded:   t.expanded[pathKey(path)],
	}, true, nil
}

func (t *Tree) appendChildren(rows *[]Row, path Path, depth int) error {
	if depth > maxTreeDepth {
		return fmt.Errorf("document is nested deeper than %d levels", maxTreeDepth)
	}
	state, err := t.container(path)
	if err != nil {
		return err
	}
	key := pathKey(path)
	limit := t.limit(key)
	if err := t.loadChildren(path, state, limit+1); err != nil {
		return err
	}

	visible := min(limit, len(state.children))
	for index := range visible {
		item := state.children[index]
		childPath := appendPath(path, uint(index))
		kind := kindOf(item.value.Type)
		label, err := valueLabel(item.value)
		if err != nil {
			return fmt.Errorf("format BSON value at %s: %w", displayPath(childPath), err)
		}
		childKey := pathKey(childPath)
		syntax := SyntaxNone
		if kind == RowScalar {
			syntax = syntaxKindOf(item.value)
		}
		row := Row{
			Path:       childPath,
			Parent:     clonePath(path),
			HasParent:  true,
			Depth:      depth,
			Key:        item.key,
			Label:      label,
			Kind:       kind,
			Syntax:     syntax,
			Expandable: kind == RowObject || kind == RowArray,
			Expanded:   t.expanded[childKey],
		}
		*rows = append(*rows, row)
		if row.Expandable && row.Expanded {
			if err := t.appendChildren(rows, childPath, depth+1); err != nil {
				return err
			}
		}
	}
	if len(state.children) > limit {
		*rows = append(*rows, Row{
			Path:      clonePath(path),
			Parent:    clonePath(path),
			HasParent: true,
			Depth:     depth,
			Label:     "Show more…",
			Kind:      RowShowMore,
		})
	}
	return nil
}

func (t *Tree) limit(key string) int {
	if limit := t.limits[key]; limit > 0 {
		return limit
	}
	return DefaultChunkSize
}

func (t *Tree) container(path Path) (*containerState, error) {
	key := pathKey(path)
	if state, ok := t.containers[key]; ok {
		return state, nil
	}
	value, ok := t.values[key]
	if !ok {
		return nil, fmt.Errorf("BSON path %s is not loaded", displayPath(path))
	}
	if value.Type != bson.TypeEmbeddedDocument && value.Type != bson.TypeArray && value.Type != bson.TypeCodeWithScope {
		return nil, fmt.Errorf("BSON path %s is not expandable", displayPath(path))
	}
	state := &containerState{value: value}
	t.containers[key] = state
	return state, nil
}

func (t *Tree) loadChildren(path Path, state *containerState, want int) error {
	if !state.initialized {
		if err := t.initializeContainer(path, state); err != nil {
			return err
		}
	}
	for len(state.children) < want && !state.complete {
		index := uint(len(state.children))
		if len(state.remaining) == 0 {
			state.complete = true
			break
		}

		// remaining excludes the container's final null byte. This prevents a
		// malformed final cstring value from consuming that byte as its own
		// terminator and appearing valid.
		element, remaining, ok := bsoncore.ReadElement(state.remaining)
		if !ok {
			return fmt.Errorf("read BSON child %d at %s: malformed element", index, displayPath(path))
		}
		rawElement := bson.RawElement(element)
		keyBytes, err := rawElementKey(rawElement)
		if err != nil {
			return fmt.Errorf("read BSON child %d key at %s: %w", index, displayPath(path), err)
		}
		if state.isArray {
			expected := strconv.FormatUint(uint64(index), 10)
			if !bytes.Equal(keyBytes, []byte(expected)) {
				return fmt.Errorf("read BSON child %d at %s: array key %q, want %q", index, displayPath(path), boundedPlain(keyBytes, keyPreviewSize), expected)
			}
		}
		value, err := rawElement.ValueErr()
		if err != nil {
			return fmt.Errorf("read BSON child %d value at %s: %w", index, displayPath(path), err)
		}
		key := boundedPlain(keyBytes, keyPreviewSize)
		if state.isArray {
			key = strconv.FormatUint(uint64(index), 10)
		}
		childPath := appendPath(path, index)
		state.children = append(state.children, child{key: key, value: value})
		t.values[pathKey(childPath)] = value
		state.remaining = remaining
	}
	return nil
}

func (t *Tree) initializeContainer(path Path, state *containerState) error {
	var document bson.Raw
	switch {
	case len(path) == 0:
		document = t.raw
	case state.value.Type == bson.TypeEmbeddedDocument:
		var ok bool
		document, ok = state.value.DocumentOK()
		if !ok {
			return fmt.Errorf("read BSON children at %s: malformed embedded document", displayPath(path))
		}
	case state.value.Type == bson.TypeArray:
		array, ok := state.value.ArrayOK()
		if !ok {
			return fmt.Errorf("read BSON children at %s: malformed array", displayPath(path))
		}
		document = bson.Raw(array)
		state.isArray = true
	case state.value.Type == bson.TypeCodeWithScope:
		_, scope, err := codeWithScopeBytes(state.value.Value)
		if err != nil {
			return fmt.Errorf("read BSON children at %s: %w", displayPath(path), err)
		}
		document = scope
	default:
		return fmt.Errorf("read BSON children at %s: value is not a container", displayPath(path))
	}
	if err := validateDocumentEnvelope(document); err != nil {
		return fmt.Errorf("read BSON children at %s: %w", displayPath(path), err)
	}
	state.remaining = document[4 : len(document)-1]
	state.initialized = true
	return nil
}

func rawElementKey(element bson.RawElement) ([]byte, error) {
	if len(element) == 0 {
		return nil, errors.New("element has no type")
	}
	end := bytes.IndexByte(element[1:], 0)
	if end < 0 {
		return nil, errors.New("element key has no null terminator")
	}
	return element[1 : end+1], nil
}

func kindOf(valueType bson.Type) RowKind {
	switch valueType {
	case bson.TypeEmbeddedDocument, bson.TypeCodeWithScope:
		return RowObject
	case bson.TypeArray:
		return RowArray
	default:
		return RowScalar
	}
}

func valueLabel(value bson.RawValue) (string, error) {
	switch value.Type {
	case bson.TypeEmbeddedDocument:
		document, ok := value.DocumentOK()
		if !ok {
			return "", errors.New("malformed embedded document")
		}
		if err := validateDocumentEnvelope(document); err != nil {
			return "", err
		}
		return "Object", nil
	case bson.TypeArray:
		array, ok := value.ArrayOK()
		if !ok {
			return "", errors.New("malformed array")
		}
		if err := validateDocumentEnvelope(bson.Raw(array)); err != nil {
			return "", err
		}
		return "Array", nil
	case bson.TypeString:
		text, err := lengthPrefixedBytes(value.Value)
		return quotedPreview(text, textPreviewSize), err
	case bson.TypeDouble:
		v, ok := value.DoubleOK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	case bson.TypeInt32:
		v, ok := value.Int32OK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return strconv.FormatInt(int64(v), 10), nil
	case bson.TypeInt64:
		v, ok := value.Int64OK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return strconv.FormatInt(v, 10), nil
	case bson.TypeBoolean:
		if len(value.Value) != 1 || value.Value[0] > 1 {
			return "", malformedValue(value.Type)
		}
		return strconv.FormatBool(value.Value[0] == 1), nil
	case bson.TypeNull:
		return emptyValueLabel(value, "null")
	case bson.TypeObjectID:
		v, ok := value.ObjectIDOK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return `ObjectId("` + v.Hex() + `")`, nil
	case bson.TypeDateTime:
		v, ok := value.TimeOK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return `ISODate("` + v.UTC().Format("2006-01-02T15:04:05.999999999Z07:00") + `")`, nil
	case bson.TypeDecimal128:
		v, ok := value.Decimal128OK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return `NumberDecimal("` + v.String() + `")`, nil
	case bson.TypeBinary:
		subtype, data, err := binaryBytes(value.Value)
		if err != nil {
			return "", err
		}
		previewLength := min(len(data), binaryPreviewSize)
		preview := base64.StdEncoding.EncodeToString(data[:previewLength])
		if previewLength < len(data) {
			preview += truncationMarker(len(data))
		}
		return fmt.Sprintf(`Binary(subtype=0x%02x, size=%d, base64=%q)`, subtype, len(data), preview), nil
	case bson.TypeRegex:
		pattern, options, err := regexBytes(value.Value)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Regex(%s, %s)", quotedPreview(pattern, textPreviewSize), quotedPreview(options, textPreviewSize)), nil
	case bson.TypeTimestamp:
		timestamp, increment, ok := value.TimestampOK()
		if !ok {
			return "", malformedValue(value.Type)
		}
		return fmt.Sprintf("Timestamp(t=%d, i=%d)", timestamp, increment), nil
	case bson.TypeUndefined:
		return emptyValueLabel(value, "undefined")
	case bson.TypeMinKey:
		return emptyValueLabel(value, "MinKey")
	case bson.TypeMaxKey:
		return emptyValueLabel(value, "MaxKey")
	case bson.TypeJavaScript:
		text, err := lengthPrefixedBytes(value.Value)
		if err != nil {
			return "", err
		}
		return "JavaScript(" + quotedPreview(text, textPreviewSize) + ")", nil
	case bson.TypeSymbol:
		text, err := lengthPrefixedBytes(value.Value)
		if err != nil {
			return "", err
		}
		return "Symbol(" + quotedPreview(text, textPreviewSize) + ")", nil
	case bson.TypeDBPointer:
		namespace, objectID, err := dbPointerBytes(value.Value)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("DBPointer(%s, ObjectId(%q))", quotedPreview(namespace, textPreviewSize), objectID.Hex()), nil
	case bson.TypeCodeWithScope:
		code, _, err := codeWithScopeBytes(value.Value)
		if err != nil {
			return "", err
		}
		return "CodeWithScope(" + quotedPreview(code, textPreviewSize) + ", Object)", nil
	default:
		previewLength := min(len(value.Value), binaryPreviewSize)
		preview := hex.EncodeToString(value.Value[:previewLength])
		if previewLength < len(value.Value) {
			preview += truncationMarker(len(value.Value))
		}
		return fmt.Sprintf("<%s raw=%s>", value.Type, preview), nil
	}
}

func malformedValue(valueType bson.Type) error {
	return fmt.Errorf("malformed %s value", valueType)
}

func emptyValueLabel(value bson.RawValue, label string) (string, error) {
	if len(value.Value) != 0 {
		return "", malformedValue(value.Type)
	}
	return label, nil
}

func lengthPrefixedBytes(raw []byte) ([]byte, error) {
	if len(raw) < 5 {
		return nil, errors.New("malformed length-prefixed BSON string")
	}
	length := int64(int32(binary.LittleEndian.Uint32(raw[:4])))
	if length < 1 || length+4 != int64(len(raw)) || raw[len(raw)-1] != 0 {
		return nil, errors.New("malformed length-prefixed BSON string")
	}
	return raw[4 : len(raw)-1], nil
}

func binaryBytes(raw []byte) (byte, []byte, error) {
	if len(raw) < 5 {
		return 0, nil, errors.New("malformed BSON binary")
	}
	length := int64(int32(binary.LittleEndian.Uint32(raw[:4])))
	if length < 0 || length+5 != int64(len(raw)) {
		return 0, nil, errors.New("malformed BSON binary length")
	}
	subtype := raw[4]
	data := raw[5:]
	if subtype != 0x02 {
		return subtype, data, nil
	}
	if len(data) < 4 {
		return 0, nil, errors.New("malformed BSON old binary payload")
	}
	nestedLength := int64(int32(binary.LittleEndian.Uint32(data[:4])))
	if nestedLength < 0 || nestedLength+4 != int64(len(data)) {
		return 0, nil, errors.New("malformed BSON old binary nested length")
	}
	return subtype, data[4:], nil
}

func regexBytes(raw []byte) ([]byte, []byte, error) {
	patternEnd := bytes.IndexByte(raw, 0)
	if patternEnd < 0 {
		return nil, nil, errors.New("malformed BSON regex pattern")
	}
	optionsStart := patternEnd + 1
	optionsEnd := bytes.IndexByte(raw[optionsStart:], 0)
	if optionsEnd < 0 || optionsStart+optionsEnd+1 != len(raw) {
		return nil, nil, errors.New("malformed BSON regex options")
	}
	return raw[:patternEnd], raw[optionsStart : optionsStart+optionsEnd], nil
}

func dbPointerBytes(raw []byte) ([]byte, bson.ObjectID, error) {
	if len(raw) < 17 {
		return nil, bson.NilObjectID, errors.New("malformed BSON DBPointer")
	}
	namespaceLength := int64(int32(binary.LittleEndian.Uint32(raw[:4])))
	if namespaceLength < 1 || namespaceLength+16 != int64(len(raw)) || raw[4+namespaceLength-1] != 0 {
		return nil, bson.NilObjectID, errors.New("malformed BSON DBPointer")
	}
	var objectID bson.ObjectID
	copy(objectID[:], raw[4+namespaceLength:])
	return raw[4 : 4+namespaceLength-1], objectID, nil
}

func codeWithScopeBytes(raw []byte) ([]byte, bson.Raw, error) {
	if len(raw) < 14 {
		return nil, nil, errors.New("malformed BSON CodeWithScope")
	}
	total := int64(int32(binary.LittleEndian.Uint32(raw[:4])))
	if total != int64(len(raw)) {
		return nil, nil, errors.New("malformed BSON CodeWithScope length")
	}
	codeLength := int64(int32(binary.LittleEndian.Uint32(raw[4:8])))
	if codeLength < 1 || 8+codeLength > int64(len(raw)) || raw[8+codeLength-1] != 0 {
		return nil, nil, errors.New("malformed BSON CodeWithScope code")
	}
	scopeStart := 8 + codeLength
	scope := bson.Raw(raw[scopeStart:])
	if err := validateDocumentEnvelope(scope); err != nil {
		return nil, nil, fmt.Errorf("malformed BSON CodeWithScope scope: %w", err)
	}
	return raw[8 : 8+codeLength-1], scope, nil
}

func quotedPreview(raw []byte, limit int) string {
	preview := raw[:min(len(raw), limit)]
	label := strconv.Quote(string(preview))
	if len(preview) < len(raw) {
		label += truncationMarker(len(raw))
	}
	return label
}

func boundedPlain(raw []byte, limit int) string {
	preview := raw[:min(len(raw), limit)]
	label := strings.ToValidUTF8(string(preview), "�")
	if len(preview) < len(raw) {
		label += truncationMarker(len(raw))
	}
	return label
}

func truncationMarker(originalBytes int) string {
	return fmt.Sprintf("…<truncated; %d bytes>", originalBytes)
}

func validateDocumentEnvelope(document bson.Raw) error {
	if len(document) < 5 {
		return fmt.Errorf("invalid BSON document length %d", len(document))
	}
	declared := int64(int32(binary.LittleEndian.Uint32(document[:4])))
	if declared != int64(len(document)) {
		return fmt.Errorf("BSON length header is %d, actual length is %d", declared, len(document))
	}
	if document[len(document)-1] != 0 {
		return errors.New("BSON document has no trailing null byte")
	}
	return nil
}

func appendPath(path Path, index uint) Path {
	result := make(Path, len(path)+1)
	copy(result, path)
	result[len(path)] = index
	return result
}

func clonePath(path Path) Path {
	return append(Path(nil), path...)
}

func pathKey(path Path) string {
	if len(path) == 0 {
		return ""
	}
	var result strings.Builder
	for _, index := range path {
		result.WriteByte('/')
		result.WriteString(strconv.FormatUint(uint64(index), 10))
	}
	return result.String()
}

func displayPath(path Path) string {
	if key := pathKey(path); key != "" {
		return key
	}
	return "/"
}

// ScalarLabel renders a BSON value for a compact table cell. Scalars use the
// same labels as the tree view; containers and arrays render as {…} and […].
func ScalarLabel(value bson.RawValue) (string, error) {
	switch value.Type {
	case bson.TypeEmbeddedDocument:
		return "{…}", nil
	case bson.TypeArray:
		return "[…]", nil
	default:
		return valueLabel(value)
	}
}

// SyntaxKindOf classifies a BSON value for syntax highlighting.
func SyntaxKindOf(value bson.RawValue) SyntaxKind {
	return syntaxKindOf(value)
}
