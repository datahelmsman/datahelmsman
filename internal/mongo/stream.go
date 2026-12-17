package mongo

import (
	"context"
	"fmt"
	"sync"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Stream calls fn for every document matching the filter, or for every result
// of the pipeline when one is given (sort and projection are appended as
// stages). The document passed to fn is only valid during the call. Streaming
// stops at the first error from fn or from the server.
func (c *Client) Stream(ctx context.Context, database, collection string, filter, projection, sort bson.D, pipeline bson.A, fn func(bson.Raw) error) error {
	if err := checkNames("export documents", database, collection); err != nil {
		return err
	}
	target := c.client.Database(database).Collection(collection)

	var (
		cursorErr error
		next      func() bool
		current   func() bson.Raw
		closeFn   func()
	)
	if pipeline != nil {
		stages := append(bson.A(nil), pipeline...)
		if len(sort) > 0 {
			stages = append(stages, bson.D{{Key: "$sort", Value: sort}})
		}
		if len(projection) > 0 {
			stages = append(stages, bson.D{{Key: "$project", Value: projection}})
		}
		cursor, err := target.Aggregate(ctx, stages, options.Aggregate().SetAllowDiskUse(true))
		if err != nil {
			return fmt.Errorf("export from %q.%q: %w", database, collection, err)
		}
		next, current = func() bool { return cursor.Next(ctx) }, func() bson.Raw { return cursor.Current }
		closeFn = func() { cursorErr = cursor.Err(); _ = cursor.Close(ctx) }
	} else {
		opts := options.Find().SetAllowDiskUse(true)
		if len(sort) > 0 {
			opts.SetSort(sort)
		}
		if len(projection) > 0 {
			opts.SetProjection(projection)
		}
		cursor, err := target.Find(ctx, filter, opts)
		if err != nil {
			return fmt.Errorf("export from %q.%q: %w", database, collection, err)
		}
		next, current = func() bool { return cursor.Next(ctx) }, func() bson.Raw { return cursor.Current }
		closeFn = func() { cursorErr = cursor.Err(); _ = cursor.Close(ctx) }
	}
	closeOnce := closeFn
	var once sync.Once
	closeFn = func() { once.Do(closeOnce) }
	defer closeFn()

	for next() {
		if err := fn(current()); err != nil {
			return err
		}
	}
	closeFn()
	if cursorErr != nil {
		return fmt.Errorf("export from %q.%q: %w", database, collection, cursorErr)
	}
	return nil
}
