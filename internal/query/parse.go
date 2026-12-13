package query

import (
	"fmt"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// FieldErrors contains independent validation failures for query-bar fields.
// A nil field means that field is valid.
type FieldErrors struct {
	Filter     error
	Projection error
	Sort       error
	Limit      error
}

// Valid reports whether every field is valid.
func (e FieldErrors) Valid() bool {
	return e.Filter == nil && e.Projection == nil && e.Sort == nil && e.Limit == nil
}

// Parse validates raw query-bar fields and returns a Query when every field is
// valid. Empty or whitespace-only BSON document fields are treated as {}.
func Parse(filter, projection, sort, limit string) (Query, FieldErrors) {
	var fieldErrors FieldErrors

	filterDocument, err := parseFilter(filter)
	if err != nil {
		fieldErrors.Filter = fmt.Errorf("filter: %w", err)
	}
	projectionDocument, err := parseDocument(projection)
	if err != nil {
		fieldErrors.Projection = fmt.Errorf("projection: %w", err)
	}
	sortDocument, err := parseDocument(sort)
	if err != nil {
		fieldErrors.Sort = fmt.Errorf("sort: %w", err)
	}
	parsedLimit, err := parseLimit(limit)
	if err != nil {
		fieldErrors.Limit = fmt.Errorf("limit: %w", err)
	}

	if !fieldErrors.Valid() {
		return Query{}, fieldErrors
	}

	parsed, err := New(filterDocument, projectionDocument, sortDocument, parsedLimit)
	if err != nil {
		// Every document has already made a BSON round trip, so this is only a
		// defensive fallback. Keep the error attached to a specific field.
		fieldErrors.Filter = fmt.Errorf("filter: cannot construct query: %w", err)
		return Query{}, fieldErrors
	}
	return parsed, fieldErrors
}

func parseFilter(input string) (bson.D, error) {
	return parseDocument(input)
}

// parseDocument accepts mongo-shell syntax (see ParseShell) as well as
// Extended JSON. Empty input is the empty document.
func parseDocument(input string) (bson.D, error) {
	if strings.TrimSpace(input) == "" {
		return bson.D{}, nil
	}
	return ParseShellDocument(input)
}

func parseLimit(input string) (int64, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return 0, fmt.Errorf("enter a base-10 integer between 1 and %d", MaxLimit)
	}
	limit, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("must be a base-10 integer between 1 and %d", MaxLimit)
	}
	if err := validateLimit(limit); err != nil {
		return 0, err
	}
	return limit, nil
}
