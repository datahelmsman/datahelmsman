package bsonfmt

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Canonical returns the document as Canonical Extended JSON. Editing uses this
// form so BSON-specific values round-trip without type loss.
func Canonical(document bson.Raw) (string, error) {
	if len(document) == 0 {
		return "", fmt.Errorf("cannot encode empty BSON document")
	}
	encoded, err := bson.MarshalExtJSON(document, true, false)
	if err != nil {
		return "", fmt.Errorf("cannot encode Canonical Extended JSON: %w", err)
	}
	return string(encoded), nil
}

// CanonicalIndent returns the document as indented Canonical Extended JSON,
// which is what the document editor shows for hand editing.
func CanonicalIndent(document bson.Raw) (string, error) {
	if len(document) == 0 {
		return "", fmt.Errorf("cannot encode empty BSON document")
	}
	encoded, err := bson.MarshalExtJSONIndent(document, true, false, "", "  ")
	if err != nil {
		return "", fmt.Errorf("cannot encode Canonical Extended JSON: %w", err)
	}
	return string(encoded), nil
}

// ParseCanonical parses Canonical Extended JSON into a raw BSON document. It
// also accepts relaxed Extended JSON, but shell shorthands are not rewritten
// here; the query bar owns that pre-parser.
func ParseCanonical(text string) (bson.Raw, error) {
	if text == "" {
		return nil, fmt.Errorf("empty document")
	}
	var document bson.Raw
	if err := bson.UnmarshalExtJSON([]byte(text), true, &document); err != nil {
		return nil, fmt.Errorf("invalid Extended JSON: %w", err)
	}
	if len(document) == 0 {
		return nil, fmt.Errorf("invalid Extended JSON: empty document")
	}
	return document, nil
}

// ParsePipeline parses an aggregation pipeline from Extended JSON. The input
// must be an array of stage documents.
func ParsePipeline(text string) (bson.A, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("empty pipeline")
	}
	var pipeline bson.A
	if err := bson.UnmarshalExtJSON([]byte(text), false, &pipeline); err != nil {
		return nil, fmt.Errorf("invalid pipeline: %w", err)
	}
	if len(pipeline) == 0 {
		return nil, fmt.Errorf("pipeline has no stages")
	}
	for index, stage := range pipeline {
		if _, ok := stage.(bson.D); !ok {
			return nil, fmt.Errorf("stage %d is not a document", index)
		}
	}
	return pipeline, nil
}
