package service

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/bsonfmt"
	"github.com/datahelmsman/datahelmsman/internal/query"
)

// Text formats of an editable document.
const (
	// FormatShell is mongo-shell syntax, easy to read and edit.
	FormatShell = "shell"
	// FormatEJSON is Canonical Extended JSON, used when shell syntax cannot
	// reproduce the stored document byte for byte.
	FormatEJSON = "ejson"
)

// ErrDocumentNotFound reports a document that does not exist.
var ErrDocumentNotFound = errors.New("document not found")

// EditText returns the text to show in the editor and its format. Shell syntax
// is used only if parsing it back yields exactly the stored bytes; otherwise
// (deprecated types, odd floats, regex flags the shell syntax drops, a field
// named like an Extended JSON wrapper, ...) it falls back to Canonical
// Extended JSON. Saving unchanged text therefore never alters a document.
func EditText(document bson.Raw) (text, format string, err error) {
	shell, shellErr := bsonfmt.Shell(document)
	if shellErr == nil {
		if back, parseErr := parseShellToRaw(shell); parseErr == nil && bytes.Equal(back, document) {
			return shell, FormatShell, nil
		}
	}
	canonical, err := bson.MarshalExtJSONIndent(document, true, false, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("format document: %w", err)
	}
	if back, parseErr := ParseEdit(string(canonical), FormatEJSON); parseErr != nil || !bytes.Equal(back, document) {
		return string(canonical), "", ErrNotEditable
	}
	return string(canonical), FormatEJSON, nil
}

// ErrNotEditable reports a document that no text format reproduces exactly.
var ErrNotEditable = errors.New("document cannot be edited safely")

func parseShellToRaw(text string) (bson.Raw, error) {
	document, err := query.ParseShellDocument(text)
	if err != nil {
		return nil, err
	}
	raw, err := bson.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode document: %w", err)
	}
	return raw, nil
}

// ParseEdit converts editor text into a document. The format must be the one
// EditText returned (the editor round-trips it in a hidden field).
func ParseEdit(text, format string) (bson.Raw, error) {
	if strings.TrimSpace(text) == "" {
		return nil, badDocument("you forgot to enter a document")
	}
	switch format {
	case FormatEJSON:
		var raw bson.Raw
		if err := bson.UnmarshalExtJSON([]byte(text), false, &raw); err != nil {
			return nil, badDocument("invalid Extended JSON: %v", err)
		}
		return raw, nil
	case FormatShell, "":
		raw, err := parseShellToRaw(text)
		if err != nil {
			return nil, badDocument("%v", err)
		}
		return raw, nil
	}
	return nil, badDocument("unknown format %q", format)
}

func badDocument(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadDocument, fmt.Sprintf(format, args...))
}

// ErrBadDocument wraps problems in user-supplied document text.
var ErrBadDocument = errors.New("invalid document")

// withID makes the edited document keep the stored _id. An edited _id that
// differs is rejected; a missing one is restored as the first field.
func withID(edited, original bson.Raw) (bson.Raw, error) {
	oldID, err := original.LookupErr("_id")
	if err != nil {
		return nil, fmt.Errorf("stored document has no _id: %w", err)
	}
	newID, err := edited.LookupErr("_id")
	if err == nil {
		if newID.Type != oldID.Type || !bytes.Equal(newID.Value, oldID.Value) {
			return nil, badDocument("_id cannot be changed")
		}
		return edited, nil
	}
	elements, err := edited.Elements()
	if err != nil {
		return nil, badDocument("%v", err)
	}
	restored := make(bson.D, 0, len(elements)+1)
	restored = append(restored, bson.E{Key: "_id", Value: oldID})
	for _, element := range elements {
		value, err := element.ValueErr()
		if err != nil {
			return nil, badDocument("%v", err)
		}
		restored = append(restored, bson.E{Key: element.Key(), Value: value})
	}
	raw, err := bson.Marshal(restored)
	if err != nil {
		return nil, fmt.Errorf("encode document: %w", err)
	}
	return raw, nil
}

var hexObjectID = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)

// ParseDocumentID reads a document id from a URL segment: Canonical Extended
// JSON as produced by DocumentID, shell syntax such as ObjectId("..."), a
// quoted string, a number, or a bare 24-digit hex ObjectId.
func ParseDocumentID(text string) (bson.RawValue, error) {
	text = strings.TrimSpace(text)
	var value any
	if hexObjectID.MatchString(text) {
		value, _ = bson.ObjectIDFromHex(text)
	} else {
		parsed, err := query.ParseShell(text)
		if err != nil {
			return bson.RawValue{}, badDocument("document id: %v", err)
		}
		value = parsed
	}
	raw, err := bson.Marshal(bson.D{{Key: "_id", Value: value}})
	if err != nil {
		return bson.RawValue{}, badDocument("document id: %v", err)
	}
	return bson.Raw(raw).Lookup("_id"), nil
}

// DocumentID returns the text identifying the document in URLs: its _id as
// Canonical Extended JSON, which keeps the exact type.
func DocumentID(document bson.Raw) (string, error) {
	id, err := document.LookupErr("_id")
	if err != nil {
		return "", fmt.Errorf("document has no _id: %w", err)
	}
	encoded, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: id}}, true, false)
	if err != nil {
		return "", fmt.Errorf("encode _id: %w", err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(string(encoded), `{"v":`), "}"), nil
}
