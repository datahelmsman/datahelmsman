package mongo

import (
	"context"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// copyBatchSize is the number of documents inserted per destination write.
const copyBatchSize = 500

// CopyCollection copies one collection from a source to a destination
// database, keeping documents as raw BSON so no type information is lost.
// The documents and secondary indexes go into a staging collection first
// and replace the destination with one rename at the end, so a failure
// part-way leaves the old destination as it was. progress reports the running
// number of copied documents and the collection's total document count; it
// may be nil. Without replace an existing destination is left alone and the
// copy fails.
func CopyCollection(ctx context.Context, source, destination *Client, sourceDB, destinationDB, collection string, replace bool, progress func(copied, total int64)) error {
	if source == nil || destination == nil {
		return fmt.Errorf("copy collection %q: missing client", collection)
	}
	if sourceDB == "" || destinationDB == "" || collection == "" {
		return fmt.Errorf("copy collection: empty database or collection name")
	}

	sourceCollection := source.client.Database(sourceDB).Collection(collection)
	stagingName := collection + ".datahelmsman_tmp"
	destinationCollection := destination.client.Database(destinationDB).Collection(stagingName)

	total, err := sourceCollection.CountDocuments(ctx, bson.D{})
	if err != nil {
		return fmt.Errorf("count %q.%q: %w", sourceDB, collection, err)
	}
	// A staging collection left behind by an earlier failure is not wanted.
	if err := destinationCollection.Drop(ctx); err != nil {
		return fmt.Errorf("drop %q.%q: %w", destinationDB, stagingName, err)
	}
	done := false
	defer func() {
		if !done {
			_ = destinationCollection.Drop(context.WithoutCancel(ctx))
		}
	}()

	// Created explicitly: an empty source without secondary indexes would
	// otherwise leave nothing to rename.
	if err := destination.client.Database(destinationDB).CreateCollection(ctx, stagingName); err != nil {
		return fmt.Errorf("create %q.%q: %w", destinationDB, stagingName, err)
	}

	cursor, err := sourceCollection.Find(ctx, bson.D{})
	if err != nil {
		return fmt.Errorf("read %q.%q: %w", sourceDB, collection, err)
	}
	var copied int64
	batch := make([]any, 0, copyBatchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if _, err := destinationCollection.InsertMany(ctx, batch); err != nil {
			return fmt.Errorf("insert documents into %q.%q: %w", destinationDB, collection, err)
		}
		batch = batch[:0]
		return nil
	}
	for cursor.Next(ctx) {
		if ctx.Err() != nil {
			_ = cursor.Close(ctx)
			return ctx.Err()
		}
		document := cursor.Current
		if len(document) == 0 {
			continue
		}
		batch = append(batch, document)
		if len(batch) >= copyBatchSize {
			if err := flush(); err != nil {
				_ = cursor.Close(ctx)
				return err
			}
			copied += copyBatchSize
			if progress != nil {
				progress(copied, total)
			}
		}
	}
	if err := cursor.Err(); err != nil {
		_ = cursor.Close(ctx)
		return fmt.Errorf("read %q.%q: %w", sourceDB, collection, err)
	}
	_ = cursor.Close(ctx)
	if err := flush(); err != nil {
		return err
	}
	copied = total
	if progress != nil {
		progress(copied, total)
	}

	if err := copyIndexes(ctx, sourceCollection, destinationCollection); err != nil {
		return fmt.Errorf("copy indexes of %q.%q: %w", sourceDB, collection, err)
	}
	rename := bson.D{
		{Key: "renameCollection", Value: destinationDB + "." + stagingName},
		{Key: "to", Value: destinationDB + "." + collection},
		{Key: "dropTarget", Value: replace},
	}
	if err := destination.client.Database("admin").RunCommand(ctx, rename).Err(); err != nil {
		return fmt.Errorf("replace %q.%q: %w", destinationDB, collection, err)
	}
	done = true
	return nil
}

// CopyDatabase copies every collection of sourceDB into destinationDB. The
// collections are copied sequentially; each is reported through onCollection
// before copying starts. onCollection may be nil.
func CopyDatabase(ctx context.Context, source, destination *Client, sourceDB, destinationDB string, progress func(copied, total int64), onCollection func(collection string)) error {
	collections, err := source.ListCollections(ctx, sourceDB)
	if err != nil {
		return err
	}
	for _, collection := range collections {
		if strings.HasSuffix(collection, ".datahelmsman_tmp") {
			continue // a staging collection of an interrupted copy
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if onCollection != nil {
			onCollection(collection)
		}
		if err := CopyCollection(ctx, source, destination, sourceDB, destinationDB, collection, true, progress); err != nil {
			return err
		}
	}
	return nil
}

// copyIndexes recreates the source collection's secondary indexes on the
// destination collection. The automatic _id index is skipped.
func copyIndexes(ctx context.Context, sourceCollection, destinationCollection *driver.Collection) error {
	specifications, err := sourceCollection.Indexes().ListSpecifications(ctx)
	if err != nil {
		return fmt.Errorf("list indexes: %w", err)
	}
	models := make([]driver.IndexModel, 0, len(specifications))
	for _, spec := range specifications {
		if spec.Name == "" || spec.Name == "_id_" {
			continue
		}
		var keys bson.D
		if err := bson.Unmarshal(spec.KeysDocument, &keys); err != nil {
			return fmt.Errorf("read index keys of %q: %w", spec.Name, err)
		}
		indexOptions := options.Index().SetName(spec.Name)
		if spec.Unique != nil {
			indexOptions.SetUnique(*spec.Unique)
		}
		if spec.Sparse != nil {
			indexOptions.SetSparse(*spec.Sparse)
		}
		if spec.ExpireAfterSeconds != nil {
			indexOptions.SetExpireAfterSeconds(*spec.ExpireAfterSeconds)
		}
		models = append(models, driver.IndexModel{Keys: keys, Options: indexOptions})
	}
	if len(models) == 0 {
		return nil
	}
	if _, err := destinationCollection.Indexes().CreateMany(ctx, models); err != nil {
		return fmt.Errorf("create indexes: %w", err)
	}
	return nil
}

// ServerStatus returns the raw serverStatus document of the connected server.
func (c *Client) ServerStatus(ctx context.Context) (bson.Raw, error) {
	result, err := c.client.Database("admin").RunCommand(ctx, bson.D{{Key: "serverStatus", Value: 1}}).Raw()
	if err != nil {
		return nil, fmt.Errorf("run serverStatus: %w", err)
	}
	return result, nil
}
