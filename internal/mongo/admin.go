package mongo

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
)

func driverIndex(keys bson.D) driver.IndexModel { return driver.IndexModel{Keys: keys} }

func checkNames(operation string, names ...string) error {
	for _, name := range names {
		if name == "" {
			return fmt.Errorf("%s: empty database or collection name", operation)
		}
	}
	return nil
}

// CreateCollection creates an empty collection, which also creates the
// database if it does not exist yet.
func (c *Client) CreateCollection(ctx context.Context, database, collection string) error {
	if err := checkNames("create collection", database, collection); err != nil {
		return err
	}
	if err := c.client.Database(database).CreateCollection(ctx, collection); err != nil {
		return fmt.Errorf("create collection %q.%q: %w", database, collection, err)
	}
	return nil
}

// DropCollection removes a collection with its documents and indexes.
func (c *Client) DropCollection(ctx context.Context, database, collection string) error {
	if err := checkNames("drop collection", database, collection); err != nil {
		return err
	}
	if err := c.client.Database(database).Collection(collection).Drop(ctx); err != nil {
		return fmt.Errorf("drop collection %q.%q: %w", database, collection, err)
	}
	return nil
}

// RenameCollection renames a collection within its database. It fails if the
// target name exists.
func (c *Client) RenameCollection(ctx context.Context, database, from, to string) error {
	if err := checkNames("rename collection", database, from, to); err != nil {
		return err
	}
	command := bson.D{
		{Key: "renameCollection", Value: database + "." + from},
		{Key: "to", Value: database + "." + to},
		{Key: "dropTarget", Value: false},
	}
	if err := c.client.Database("admin").RunCommand(ctx, command).Err(); err != nil {
		return fmt.Errorf("rename collection %q.%q to %q: %w", database, from, to, err)
	}
	return nil
}

// DropDatabase removes a database with everything in it.
func (c *Client) DropDatabase(ctx context.Context, database string) error {
	if err := checkNames("drop database", database); err != nil {
		return err
	}
	if err := c.client.Database(database).Drop(ctx); err != nil {
		return fmt.Errorf("drop database %q: %w", database, err)
	}
	return nil
}

// DeleteMany deletes every document matching filter and returns the count. An
// empty filter would delete everything, so it is refused.
func (c *Client) DeleteMany(ctx context.Context, database, collection string, filter bson.D) (int64, error) {
	if err := checkNames("delete documents", database, collection); err != nil {
		return 0, err
	}
	if len(filter) == 0 {
		return 0, errors.New("delete documents: refusing an empty filter")
	}
	result, err := c.client.Database(database).Collection(collection).DeleteMany(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("delete documents from %q.%q: %w", database, collection, err)
	}
	return result.DeletedCount, nil
}

// CreateIndex creates an index on the given key specification, for example
// {name: 1}, and returns the generated index name.
func (c *Client) CreateIndex(ctx context.Context, database, collection string, keys bson.D) (string, error) {
	if err := checkNames("create index", database, collection); err != nil {
		return "", err
	}
	if len(keys) == 0 {
		return "", errors.New("create index: no keys")
	}
	name, err := c.client.Database(database).Collection(collection).Indexes().CreateOne(ctx, driverIndex(keys))
	if err != nil {
		return "", fmt.Errorf("create index on %q.%q: %w", database, collection, err)
	}
	return name, nil
}

// DropIndex removes the named index. The _id index cannot be dropped.
func (c *Client) DropIndex(ctx context.Context, database, collection, name string) error {
	if err := checkNames("drop index", database, collection, name); err != nil {
		return err
	}
	if err := c.client.Database(database).Collection(collection).Indexes().DropOne(ctx, name); err != nil {
		return fmt.Errorf("drop index %q on %q.%q: %w", name, database, collection, err)
	}
	return nil
}
