package mongo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/query"
)

// InsertOne inserts document into the collection.
func (c *Client) InsertOne(ctx context.Context, database, collection string, document bson.Raw) error {
	if err := checkWriteTarget(database, collection); err != nil {
		return err
	}
	if len(document) == 0 {
		return errors.New("insert document: empty document")
	}

	if _, err := c.client.Database(database).Collection(collection).InsertOne(ctx, document); err != nil {
		return fmt.Errorf("insert document into %q.%q: %w", database, collection, err)
	}
	return nil
}

// ReplaceOne replaces the document with the given _id value. It fails when no
// document matches, which also catches edited _id values.
func (c *Client) ReplaceOne(ctx context.Context, database, collection string, id bson.RawValue, replacement bson.Raw) error {
	if err := checkWriteTarget(database, collection); err != nil {
		return err
	}
	if len(replacement) == 0 {
		return errors.New("replace document: empty replacement")
	}

	filter := bson.D{{Key: "_id", Value: id}}
	result, err := c.client.Database(database).Collection(collection).ReplaceOne(ctx, filter, replacement)
	if err != nil {
		return fmt.Errorf("replace document in %q.%q: %w", database, collection, err)
	}
	if result.MatchedCount == 0 {
		return errors.New("no document matched the saved _id; the document may have been deleted or its _id changed")
	}
	return nil
}

// DeleteOne deletes the document with the given _id value. It fails when no
// document matched.
func (c *Client) DeleteOne(ctx context.Context, database, collection string, id bson.RawValue) error {
	if err := checkWriteTarget(database, collection); err != nil {
		return err
	}

	filter := bson.D{{Key: "_id", Value: id}}
	result, err := c.client.Database(database).Collection(collection).DeleteOne(ctx, filter)
	if err != nil {
		return fmt.Errorf("delete document from %q.%q: %w", database, collection, err)
	}
	if result.DeletedCount == 0 {
		return errors.New("no document matched the deleted _id")
	}
	return nil
}

// ListIndexes returns the collection's index specifications. The sizes map
// reports the on-disk size in bytes of the index with that name; a missing
// entry means the size is unknown.
func (c *Client) ListIndexes(ctx context.Context, database, collection string) ([]bson.Raw, map[string]int64, error) {
	if database == "" {
		return nil, nil, errors.New("list indexes: empty database name")
	}
	if collection == "" {
		return nil, nil, errors.New("list indexes: empty collection name")
	}

	cursor, err := c.client.Database(database).Collection(collection).Indexes().List(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list indexes of %q.%q: %w", database, collection, err)
	}
	var specifications []bson.Raw
	if err := cursor.All(ctx, &specifications); err != nil {
		return nil, nil, fmt.Errorf("read indexes of %q.%q: %w", database, collection, err)
	}

	sizes := make(map[string]int64)
	if stats, err := c.client.Database(database).RunCommand(ctx, bson.D{{Key: "collStats", Value: collection}}).Raw(); err == nil {
		if document, ok := stats.Lookup("indexSizes").DocumentOK(); ok {
			if elements, err := document.Elements(); err == nil {
				for _, element := range elements {
					if size := rawNumber(element.Value()); size >= 0 {
						sizes[element.Key()] = size
					}
				}
			}
		}
	}
	return specifications, sizes, nil
}

// Explain runs a queryPlanner explain for q and summarizes the winning plan.
func (c *Client) Explain(ctx context.Context, database, collection string, q query.Query) (string, error) {
	if database == "" {
		return "", errors.New("explain query: empty database name")
	}
	if collection == "" {
		return "", errors.New("explain query: empty collection name")
	}
	if err := q.Validate(); err != nil {
		return "", fmt.Errorf("explain query: invalid query: %w", err)
	}

	command := bson.D{
		{Key: "explain", Value: bson.D{
			{Key: "find", Value: collection},
			{Key: "filter", Value: q.Filter()},
			{Key: "sort", Value: q.Sort()},
			{Key: "limit", Value: q.Limit()},
			{Key: "projection", Value: q.Projection()},
		}},
		{Key: "verbosity", Value: "queryPlanner"},
	}
	raw, err := c.client.Database(database).RunCommand(ctx, command).Raw()
	if err != nil {
		return "", fmt.Errorf("explain query on %q.%q: %w", database, collection, err)
	}
	summary, err := winningPlanSummary(raw)
	if err != nil {
		return "", fmt.Errorf("explain query on %q.%q: %w", database, collection, err)
	}
	return summary, nil
}

// winningPlanSummary flattens the winning plan into a stage chain such as
// "FETCH → IXSCAN (name_1)" or "COLLSCAN".
func winningPlanSummary(raw bson.Raw) (string, error) {
	plan, err := raw.LookupErr("queryPlanner", "winningPlan")
	if err != nil {
		return "", errors.New("explain result has no winning plan")
	}
	stages, err := planStages(plan)
	if err != nil {
		return "", err
	}
	if len(stages) == 0 {
		return "", errors.New("explain result has an empty winning plan")
	}
	return strings.Join(stages, " → "), nil
}

func planStages(plan bson.RawValue) ([]string, error) {
	document, ok := plan.DocumentOK()
	if !ok {
		return nil, errors.New("explain plan stage is not a document")
	}
	var stages []string
	if name, ok := document.Lookup("stage").StringValueOK(); ok {
		stage := name
		if index, ok := document.Lookup("indexName").StringValueOK(); ok {
			stage = name + " (" + index + ")"
		}
		stages = append(stages, stage)
	}

	if input, err := document.LookupErr("inputStage"); err == nil {
		nested, err := planStages(input)
		if err != nil {
			return nil, err
		}
		return append(stages, nested...), nil
	}
	if inputs, ok := document.Lookup("inputStages").ArrayOK(); ok {
		if values, err := inputs.Values(); err == nil {
			for _, item := range values {
				nested, err := planStages(item)
				if err != nil {
					return nil, err
				}
				stages = append(stages, nested...)
			}
		}
	}
	return stages, nil
}

// rawNumber extracts a numeric BSON value of any integer width, or -1 when
// the value is not numeric.
func rawNumber(value bson.RawValue) int64 {
	switch value.Type {
	case bson.TypeInt32:
		number, _ := value.Int32OK()
		return int64(number)
	case bson.TypeInt64:
		number, _ := value.Int64OK()
		return number
	case bson.TypeDouble:
		number, _ := value.DoubleOK()
		return int64(number)
	default:
		return -1
	}
}

func checkWriteTarget(database, collection string) error {
	if database == "" {
		return errors.New("empty database name")
	}
	if collection == "" {
		return errors.New("empty collection name")
	}
	return nil
}

// Aggregate executes an aggregation pipeline and returns the raw result
// documents.
func (c *Client) Aggregate(ctx context.Context, database, collection string, pipeline bson.A) ([]bson.Raw, error) {
	if database == "" {
		return nil, errors.New("aggregate: empty database name")
	}
	if collection == "" {
		return nil, errors.New("aggregate: empty collection name")
	}
	if len(pipeline) == 0 {
		return nil, errors.New("aggregate: empty pipeline")
	}

	cursor, err := c.client.Database(database).Collection(collection).Aggregate(ctx, pipeline)
	if err != nil {
		return nil, fmt.Errorf("aggregate on %q.%q: %w", database, collection, err)
	}
	var documents []bson.Raw
	if err := cursor.All(ctx, &documents); err != nil {
		return nil, fmt.Errorf("read aggregate result from %q.%q: %w", database, collection, err)
	}
	return documents, nil
}

// InsertMany inserts documents into the collection in one batch.
func (c *Client) InsertMany(ctx context.Context, database, collection string, documents []bson.Raw) error {
	if err := checkWriteTarget(database, collection); err != nil {
		return err
	}
	if len(documents) == 0 {
		return errors.New("insert documents: no documents")
	}

	batch := make([]any, len(documents))
	for index, document := range documents {
		if len(document) == 0 {
			return errors.New("insert documents: empty document")
		}
		batch[index] = document
	}
	if _, err := c.client.Database(database).Collection(collection).InsertMany(ctx, batch); err != nil {
		return fmt.Errorf("insert documents into %q.%q: %w", database, collection, err)
	}
	return nil
}
