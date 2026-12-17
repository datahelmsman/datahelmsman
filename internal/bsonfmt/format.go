package bsonfmt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/x/bsonx/bsoncore"
)

const (
	fullDocumentLimit = 64 * 1024
	previewFieldLimit = 32
	previewValueLimit = 4 * 1024
)

// Format converts a raw BSON document to indented Relaxed Extended JSON.
// Extended JSON wrappers are retained so BSON-specific values remain visible.
func Format(document bson.Raw) (string, error) {
	extendedJSON, err := bson.MarshalExtJSON(document, false, false)
	if err != nil {
		return "", fmt.Errorf("marshal BSON as Relaxed Extended JSON: %w", err)
	}

	var formatted bytes.Buffer
	if err := json.Indent(&formatted, extendedJSON, "", "  "); err != nil {
		return "", fmt.Errorf("indent Relaxed Extended JSON: %w", err)
	}
	return formatted.String(), nil
}

// FormatPreview formats ordinary documents in full and creates bounded Relaxed
// Extended JSON previews for large documents. The preview keeps the UI from
// shaping megabytes of text while making every omission explicit.
func FormatPreview(document bson.Raw) (string, error) {
	if len(document) <= fullDocumentLimit {
		return Format(document)
	}

	preview := make(bson.D, 0, previewFieldLimit+1)
	for index := range uint(previewFieldLimit) {
		element, err := document.IndexErr(index)
		if errors.Is(err, bsoncore.ErrOutOfBounds) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read large BSON preview field %d: %w", index, err)
		}

		value := element.Value()
		if len(value.Value) > previewValueLimit {
			preview = append(preview, bson.E{
				Key: element.Key(),
				Value: fmt.Sprintf(
					"<%s value omitted from preview: %d raw bytes>",
					value.Type,
					len(value.Value),
				),
			})
			continue
		}

		var decoded any
		if err := value.Unmarshal(&decoded); err != nil {
			return "", fmt.Errorf("decode preview field %q: %w", element.Key(), err)
		}
		preview = append(preview, bson.E{Key: element.Key(), Value: decoded})
	}
	preview = append(preview, bson.E{
		Key: "$datahelmsmanPreview",
		Value: fmt.Sprintf(
			"large document: %d raw bytes; showing at most %d fields and %d raw bytes per value",
			len(document),
			previewFieldLimit,
			previewValueLimit,
		),
	})

	rawPreview, err := bson.Marshal(preview)
	if err != nil {
		return "", fmt.Errorf("marshal large BSON preview: %w", err)
	}
	return Format(rawPreview)
}
