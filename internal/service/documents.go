package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/query"
)

// Errors reported to the caller; the web layer maps them to redirects or
// messages.
var (
	// ErrBadQuery wraps problems in user-supplied query input.
	ErrBadQuery = errors.New("invalid query")
	// ErrDatabaseNotFound reports a database that does not exist.
	ErrDatabaseNotFound = errors.New("database not found")
	// ErrCollectionNotFound reports a collection that does not exist.
	ErrCollectionNotFound = errors.New("collection not found")
)

// DefaultPageSize is the number of documents per page when none is configured.
const DefaultPageSize = 10

// DocumentsRequest is the collection view's query, as typed by the user.
type DocumentsRequest struct {
	// Key, Value and Type form the simple search; Type is one of S, N, O, R, U, J.
	Key, Value, Type string
	// Query is a mongo-shell filter document, or a pipeline when Aggregate is set.
	Query string
	// Projection is a mongo-shell projection document.
	Projection string
	// Aggregate treats a Query array as an aggregation pipeline.
	Aggregate bool
	// Sort is the column order, applied in sequence.
	Sort bson.D
	// Order is a mongo-shell sort document such as {age: -1, name: 1}. When it is
	// not empty it replaces Sort.
	Order string
	// Skip is the number of documents to skip.
	Skip int64
}

// DocumentsResult is one page of documents plus the total match count.
type DocumentsResult struct {
	Items []bson.Raw
	Count int64
	Skip  int64
	Limit int64
}

var (
	objectIDText = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)
	uuidText     = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

func badQuery(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadQuery, fmt.Sprintf(format, args...))
}

// simpleValue converts the simple-search value by its type letter. The default
// type S also matches the typed form of values that look like an ObjectId, a
// UUID or a boolean, so pasting an _id works without choosing a type.
func simpleValue(kind, value string) (any, error) {
	switch strings.ToUpper(kind) {
	case "S", "":
		switch {
		case objectIDText.MatchString(value):
			id, _ := bson.ObjectIDFromHex(value)
			return bson.D{{Key: "$in", Value: bson.A{value, id}}}, nil
		case uuidText.MatchString(value):
			uuid, _ := query.ParseUUID(value)
			return bson.D{{Key: "$in", Value: bson.A{value, uuid}}}, nil
		case strings.EqualFold(value, "true"):
			return bson.D{{Key: "$in", Value: bson.A{value, true}}}, nil
		case strings.EqualFold(value, "false"):
			return bson.D{{Key: "$in", Value: bson.A{value, false}}}, nil
		}
		return value, nil
	case "J":
		parsed, err := query.ParseShell(value)
		if err != nil {
			return nil, badQuery("value: %v", err)
		}
		return parsed, nil
	case "N":
		number, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || math.IsNaN(number) {
			return nil, badQuery("value %q is not a number", value)
		}
		if number == math.Trunc(number) && math.Abs(number) <= math.MaxInt32 {
			return int32(number), nil
		}
		return number, nil
	case "O":
		id, err := bson.ObjectIDFromHex(value)
		if err != nil {
			return nil, badQuery("value %q is not an ObjectId", value)
		}
		return id, nil
	case "R":
		return bson.Regex{Pattern: value, Options: "i"}, nil
	case "U":
		uuid, err := query.ParseUUID(value)
		if err != nil {
			return nil, badQuery("value %q is not a UUID", value)
		}
		return uuid, nil
	}
	return nil, badQuery("unknown query type %q", kind)
}

// filterOrPipeline returns the find filter, or a non-nil pipeline when the
// request asks for an aggregation.
func filterOrPipeline(request DocumentsRequest) (filter bson.D, pipeline bson.A, err error) {
	if request.Key != "" && request.Value != "" {
		value, err := simpleValue(request.Type, request.Value)
		if err != nil {
			return nil, nil, err
		}
		return bson.D{{Key: request.Key, Value: value}}, nil, nil
	}
	if strings.TrimSpace(request.Query) == "" {
		return bson.D{}, nil, nil
	}
	parsed, err := query.ParseShell(request.Query)
	if err != nil {
		return nil, nil, badQuery("%v", err)
	}
	switch value := parsed.(type) {
	case bson.D:
		return value, nil, nil
	case bson.A:
		if !request.Aggregate {
			return nil, nil, badQuery("an array is only valid as an aggregation pipeline (tick Aggregate)")
		}
		if len(value) == 0 {
			return bson.D{}, nil, nil
		}
		for index, stage := range value {
			if _, ok := stage.(bson.D); !ok {
				return nil, nil, badQuery("pipeline stage %d is not a document", index)
			}
		}
		return nil, value, nil
	}
	return nil, nil, badQuery("query must be a document or, with Aggregate, an array")
}

func parseProjection(text string) (bson.D, error) {
	if strings.TrimSpace(text) == "" {
		return bson.D{}, nil
	}
	projection, err := query.ParseShellDocument(text)
	if err != nil {
		return nil, badQuery("projection: %v", err)
	}
	return projection, nil
}

// resolveSort returns the sort to apply: the typed Order when given, else the
// column-header sort.
func resolveSort(request DocumentsRequest) (bson.D, error) {
	if strings.TrimSpace(request.Order) == "" {
		return request.Sort, nil
	}
	order, err := query.ParseShellDocument(request.Order)
	if err != nil {
		return nil, badQuery("sort: %v", err)
	}
	for _, element := range order {
		switch value := element.Value.(type) {
		case int32, int64, float64:
			if number, _ := toFloat(value); number != 1 && number != -1 {
				return nil, badQuery("sort: %s must be 1 or -1", element.Key)
			}
		case bson.D:
			if len(value) != 1 || value[0].Key != "$meta" {
				return nil, badQuery("sort: %s must be 1, -1 or {$meta: ...}", element.Key)
			}
		default:
			return nil, badQuery("sort: %s must be 1 or -1", element.Key)
		}
	}
	return order, nil
}

func toFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case float64:
		return number, true
	}
	return 0, false
}

// aggregatePages wraps a pipeline so one round trip returns a page and the
// total count.
func aggregatePages(pipeline bson.A, sort, projection bson.D, skip, limit int64) bson.A {
	stages := slices.Clone(pipeline)
	if len(sort) > 0 {
		stages = append(stages, bson.D{{Key: "$sort", Value: sort}})
	}
	items := bson.A{
		bson.D{{Key: "$skip", Value: skip}},
		bson.D{{Key: "$limit", Value: limit}},
	}
	if len(projection) > 0 {
		items = append(items, bson.D{{Key: "$project", Value: projection}})
	}
	return append(stages, bson.D{{Key: "$facet", Value: bson.D{
		{Key: "count", Value: bson.A{bson.D{{Key: "$count", Value: "count"}}}},
		{Key: "items", Value: items},
	}}})
}

// Documents returns one page of the collection's documents.
func (p *Pool) Documents(ctx context.Context, name, database, collection string, request DocumentsRequest) (DocumentsResult, error) {
	filter, pipeline, err := filterOrPipeline(request)
	if err != nil {
		return DocumentsResult{}, err
	}
	projection, err := parseProjection(request.Projection)
	if err != nil {
		return DocumentsResult{}, err
	}
	skip := max(request.Skip, 0)
	limit := p.PageSize()
	sortOrder, err := resolveSort(request)
	if err != nil {
		return DocumentsResult{}, err
	}
	if sortOrder == nil {
		sortOrder = bson.D{} // a nil document cannot be encoded as BSON
	}

	client, err := p.client(ctx, name)
	if err != nil {
		return DocumentsResult{}, err
	}
	if err := requireCollection(ctx, client, database, collection); err != nil {
		return DocumentsResult{}, err
	}
	result := DocumentsResult{Skip: skip, Limit: limit}

	if pipeline != nil {
		pages, err := client.Aggregate(ctx, database, collection, aggregatePages(pipeline, sortOrder, projection, skip, limit))
		if err != nil {
			return DocumentsResult{}, badQuery("%v", err)
		}
		if len(pages) == 1 {
			var decoded struct {
				Count []struct{ Count int64 }
				Items []bson.Raw
			}
			if err := bson.Unmarshal(pages[0], &decoded); err != nil {
				return DocumentsResult{}, fmt.Errorf("decode aggregate result: %w", err)
			}
			result.Items = decoded.Items
			if len(decoded.Count) > 0 {
				result.Count = decoded.Count[0].Count
			}
		}
		return result, nil
	}

	parsed, err := query.New(filter, projection, sortOrder, limit)
	if err != nil {
		return DocumentsResult{}, badQuery("%v", err)
	}
	if result.Items, err = client.Find(ctx, database, collection, parsed, query.Page{Skip: skip}); err != nil {
		return DocumentsResult{}, badQuery("%v", err)
	}
	if result.Count, err = client.CountDocuments(ctx, database, collection, filter); err != nil {
		return DocumentsResult{}, badQuery("%v", err)
	}
	return result, nil
}

// Databases lists the databases of a connection, sorted.
func (p *Pool) Databases(ctx context.Context, name string) ([]string, error) {
	client, err := p.client(ctx, name)
	if err != nil {
		return nil, err
	}
	names, err := client.ListDatabases(ctx)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// Collections lists the collections of a database, sorted. A database that
// does not exist yields ErrDatabaseNotFound.
func (p *Pool) Collections(ctx context.Context, name, database string) ([]string, error) {
	client, err := p.client(ctx, name)
	if err != nil {
		return nil, err
	}
	return collectionsOf(ctx, client, database)
}

type lister interface {
	ListDatabases(ctx context.Context) ([]string, error)
	ListCollections(ctx context.Context, database string) ([]string, error)
}

func collectionsOf(ctx context.Context, client lister, database string) ([]string, error) {
	databases, err := client.ListDatabases(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(databases, database) {
		return nil, fmt.Errorf("%w: %q", ErrDatabaseNotFound, database)
	}
	names, err := client.ListCollections(ctx, database)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

func requireCollection(ctx context.Context, client lister, database, collection string) error {
	names, err := collectionsOf(ctx, client, database)
	if err != nil {
		return err
	}
	if !slices.Contains(names, collection) {
		return fmt.Errorf("%w: %q", ErrCollectionNotFound, collection)
	}
	return nil
}

// QueryJSON is a collection query written as MongoDB Extended JSON, the form
// code snippets embed.
type QueryJSON struct {
	// Filter, Projection and Sort are JSON objects, empty when unused.
	Filter, Projection, Sort string
	// Pipeline is a JSON array; set when the request aggregates.
	Pipeline string
	// Limit is the page size.
	Limit int64
}

// QueryJSON renders what Documents would run as Extended JSON. It needs no
// connection.
func (p *Pool) QueryJSON(request DocumentsRequest) (QueryJSON, error) {
	filter, pipeline, err := filterOrPipeline(request)
	if err != nil {
		return QueryJSON{}, err
	}
	projection, err := parseProjection(request.Projection)
	if err != nil {
		return QueryJSON{}, err
	}
	sortOrder, err := resolveSort(request)
	if err != nil {
		return QueryJSON{}, err
	}
	out := QueryJSON{Limit: p.PageSize()}
	document := func(value bson.D) (string, error) {
		if len(value) == 0 {
			return "", nil
		}
		text, err := bson.MarshalExtJSON(value, false, false)
		return string(text), err
	}
	if pipeline != nil {
		stages := slices.Clone(pipeline)
		if len(sortOrder) > 0 {
			stages = append(stages, bson.D{{Key: "$sort", Value: sortOrder}})
		}
		if len(projection) > 0 {
			stages = append(stages, bson.D{{Key: "$project", Value: projection}})
		}
		parts := make([]string, len(stages))
		for index, stage := range stages {
			text, err := bson.MarshalExtJSON(stage, false, false)
			if err != nil {
				return QueryJSON{}, fmt.Errorf("render pipeline: %w", err)
			}
			parts[index] = string(text)
		}
		out.Pipeline = "[" + strings.Join(parts, ", ") + "]"
		return out, nil
	}
	if out.Filter, err = document(filter); err != nil {
		return QueryJSON{}, fmt.Errorf("render filter: %w", err)
	}
	if out.Projection, err = document(projection); err != nil {
		return QueryJSON{}, fmt.Errorf("render projection: %w", err)
	}
	if out.Sort, err = document(sortOrder); err != nil {
		return QueryJSON{}, fmt.Errorf("render sort: %w", err)
	}
	return out, nil
}
