package query

import (
	"bytes"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	// DefaultLimit is the number of documents requested by a default Query.
	DefaultLimit int64 = 50
	// MaxLimit is the largest accepted query limit.
	MaxLimit int64 = 200
)

// Query is a validated query value. Its BSON documents are kept private, and
// all constructors and accessors copy them so mutable BSON cannot be aliased by
// callers.
type Query struct {
	filter     bson.D
	projection bson.D
	sort       bson.D
	limit      int64
}

// Default returns the default query.
func Default() Query {
	return Query{
		filter:     bson.D{},
		projection: bson.D{},
		sort:       bson.D{{Key: "_id", Value: int32(1)}},
		limit:      DefaultLimit,
	}
}

// New constructs a Query by taking deep copies of its BSON documents.
func New(filter, projection, sort bson.D, limit int64) (Query, error) {
	if err := validateLimit(limit); err != nil {
		return Query{}, err
	}

	filterCopy, err := cloneDocument(filter)
	if err != nil {
		return Query{}, fmt.Errorf("filter: %w", err)
	}
	projectionCopy, err := cloneDocument(projection)
	if err != nil {
		return Query{}, fmt.Errorf("projection: %w", err)
	}
	sortCopy, err := cloneDocument(sort)
	if err != nil {
		return Query{}, fmt.Errorf("sort: %w", err)
	}

	return Query{
		filter:     filterCopy,
		projection: projectionCopy,
		sort:       sortCopy,
		limit:      limit,
	}, nil
}

// Filter returns a deep copy of the filter document.
func (q Query) Filter() bson.D {
	return cloneValidatedDocument(q.filter)
}

// Projection returns a deep copy of the projection document.
func (q Query) Projection() bson.D {
	return cloneValidatedDocument(q.projection)
}

// Sort returns a deep copy of the sort document.
func (q Query) Sort() bson.D {
	return cloneValidatedDocument(q.sort)
}

// Limit returns the maximum number of documents requested.
func (q Query) Limit() int64 {
	return q.limit
}

// Valid reports whether q is safe to execute. In particular, the zero Query
// is invalid; callers must construct queries with New or Default.
func (q Query) Valid() bool {
	return q.Validate() == nil
}

// Validate reports whether q is safe to execute.
func (q Query) Validate() error {
	if err := validateLimit(q.limit); err != nil {
		return err
	}
	if _, err := cloneDocument(q.filter); err != nil {
		return fmt.Errorf("filter: %w", err)
	}
	if _, err := cloneDocument(q.projection); err != nil {
		return fmt.Errorf("projection: %w", err)
	}
	if _, err := cloneDocument(q.sort); err != nil {
		return fmt.Errorf("sort: %w", err)
	}
	return nil
}

// Clone returns a deep copy suitable for an independent state snapshot.
func (q Query) Clone() Query {
	return Query{
		filter:     cloneValidatedDocument(q.filter),
		projection: cloneValidatedDocument(q.projection),
		sort:       cloneValidatedDocument(q.sort),
		limit:      q.limit,
	}
}

// Equal reports whether two queries contain equal BSON values and limits.
func (q Query) Equal(other Query) bool {
	return q.limit == other.limit &&
		documentsEqual(q.filter, other.filter) &&
		documentsEqual(q.projection, other.projection) &&
		documentsEqual(q.sort, other.sort)
}

func documentsEqual(left, right bson.D) bool {
	leftBSON, leftErr := bson.Marshal(left)
	rightBSON, rightErr := bson.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return bytes.Equal(leftBSON, rightBSON)
}

func validateLimit(limit int64) error {
	if limit < 1 || limit > MaxLimit {
		return fmt.Errorf("limit must be between 1 and %d", MaxLimit)
	}
	return nil
}

func cloneDocument(document bson.D) (bson.D, error) {
	encoded, err := bson.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("cannot encode BSON document: %w", err)
	}

	var clone bson.D
	if err := bson.Unmarshal(encoded, &clone); err != nil {
		return nil, fmt.Errorf("cannot copy BSON document: %w", err)
	}
	return clone, nil
}

func cloneValidatedDocument(document bson.D) bson.D {
	clone, _ := cloneDocument(document)
	return clone
}
