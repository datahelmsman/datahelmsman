package mongo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/datahelmsman/datahelmsman/internal/query"
)

// Client is a context-aware wrapper around the MongoDB driver client.
type Client struct {
	client *driver.Client
}

// Connect creates a client and verifies that the server is reachable.
func Connect(ctx context.Context, uri string) (*Client, error) {
	if uri == "" {
		return nil, errors.New("connect to MongoDB: empty URI")
	}

	client, err := driver.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(10 * time.Second))
	if err != nil {
		return nil, fmt.Errorf("connect to MongoDB: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		if disconnectErr := client.Disconnect(context.Background()); disconnectErr != nil {
			return nil, fmt.Errorf("ping MongoDB: %w (disconnect after failed ping: %v)", err, disconnectErr)
		}
		return nil, fmt.Errorf("ping MongoDB: %w", err)
	}

	return &Client{client: client}, nil
}

// Close disconnects the client.
func (c *Client) Close(ctx context.Context) error {
	if err := c.client.Disconnect(ctx); err != nil {
		return fmt.Errorf("disconnect from MongoDB: %w", err)
	}
	return nil
}

// ListDatabases returns the names of databases visible to the client.
func (c *Client) ListDatabases(ctx context.Context) ([]string, error) {
	names, err := c.client.ListDatabaseNames(ctx, bson.D{})
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	return names, nil
}

// ListCollections returns the collection names in database.
func (c *Client) ListCollections(ctx context.Context, database string) ([]string, error) {
	if database == "" {
		return nil, errors.New("list collections: empty database name")
	}

	names, err := c.client.Database(database).ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return nil, fmt.Errorf("list collections in database %q: %w", database, err)
	}
	return names, nil
}

// Find executes q for the given page and returns raw BSON documents.
func (c *Client) Find(ctx context.Context, database, collection string, q query.Query, page query.Page) ([]bson.Raw, error) {
	if database == "" {
		return nil, errors.New("find documents: empty database name")
	}
	if collection == "" {
		return nil, errors.New("find documents: empty collection name")
	}
	if err := q.Validate(); err != nil {
		return nil, fmt.Errorf("find documents: invalid query: %w", err)
	}

	filter := q.Filter()
	if page.After != nil {
		// $and keeps a user filter on _id working alongside the range bound.
		filter = bson.D{{Key: "$and", Value: bson.A{
			filter,
			bson.D{{Key: "_id", Value: bson.D{{Key: "$gt", Value: *page.After}}}},
		}}}
	}

	opts := options.Find().
		SetProjection(q.Projection()).
		SetSort(q.Sort()).
		SetLimit(q.Limit()).
		SetSkip(page.Skip)
	cursor, err := c.client.Database(database).Collection(collection).Find(ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("find documents in %q.%q: %w", database, collection, err)
	}
	var documents []bson.Raw
	if err := cursor.All(ctx, &documents); err != nil {
		return nil, fmt.Errorf("read documents from %q.%q: %w", database, collection, err)
	}
	return documents, nil
}

// EstimatedDocumentCount returns the collection's fast approximate count.
func (c *Client) EstimatedDocumentCount(ctx context.Context, database, collection string) (int64, error) {
	if database == "" {
		return 0, errors.New("estimate document count: empty database name")
	}
	if collection == "" {
		return 0, errors.New("estimate document count: empty collection name")
	}

	count, err := c.client.Database(database).Collection(collection).EstimatedDocumentCount(ctx)
	if err != nil {
		return 0, fmt.Errorf("estimate document count in %q.%q: %w", database, collection, err)
	}
	return count, nil
}

// CountDocuments returns the exact number of documents matching filter.
func (c *Client) CountDocuments(ctx context.Context, database, collection string, filter bson.D) (int64, error) {
	if database == "" {
		return 0, errors.New("count documents: empty database name")
	}
	if collection == "" {
		return 0, errors.New("count documents: empty collection name")
	}

	count, err := c.client.Database(database).Collection(collection).CountDocuments(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("count documents in %q.%q: %w", database, collection, err)
	}
	return count, nil
}
