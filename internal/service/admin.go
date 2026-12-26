package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/mongo"
	"github.com/datahelmsman/datahelmsman/internal/query"
)

// Errors of the administration operations.
var (
	// ErrBadName reports an invalid database, collection or index name.
	ErrBadName = errors.New("invalid name")
	// ErrReadOnlyConnection reports a write to a connection marked read-only.
	ErrReadOnlyConnection = errors.New("connection is read-only")
	// ErrAlreadyExists reports a target that exists and was not to be replaced.
	ErrAlreadyExists = errors.New("already exists")
	// ErrSameTarget reports a copy whose source and destination are the same.
	ErrSameTarget = errors.New("source and destination are the same")
)

var collectionNamePattern = regexp.MustCompile(`^[/A-Za-z_-][\w./-]*$`)

// ValidateDatabaseName follows MongoDB's naming restrictions as mongo-express
// applies them: 1-63 characters, none of space " $ * . / : < > ? |.
func ValidateDatabaseName(name string) error {
	if name == "" || len(name) > 63 || strings.ContainsAny(name, ` "$*./:<>?|`) {
		return fmt.Errorf("%w: database %q", ErrBadName, name)
	}
	return nil
}

// ValidateCollectionName requires a letter, underscore, hyphen or slash first,
// then letters, digits, underscores, hyphens, dots or slashes.
func ValidateCollectionName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: you forgot to enter a collection name", ErrBadName)
	}
	if !collectionNamePattern.MatchString(name) {
		return fmt.Errorf("%w: collection %q", ErrBadName, name)
	}
	return nil
}

// writeClient returns the client of a connection that accepts writes.
func (p *Pool) writeClient(ctx context.Context, name string) (*mongo.Client, error) {
	if err := p.mayWrite(name); err != nil {
		return nil, err
	}
	return p.client(ctx, name)
}

// CreateDatabase creates a database by creating its first collection.
func (p *Pool) CreateDatabase(ctx context.Context, name, database, firstCollection string) error {
	if err := ValidateDatabaseName(database); err != nil {
		return err
	}
	if firstCollection == "" {
		firstCollection = "delete_me" // same placeholder mongo-express uses
	}
	if err := ValidateCollectionName(firstCollection); err != nil {
		return err
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	names, err := client.ListDatabases(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(names, database) {
		return fmt.Errorf("%w: database %q", ErrAlreadyExists, database)
	}
	return client.CreateCollection(ctx, database, firstCollection)
}

// DropDatabase deletes a database.
func (p *Pool) DropDatabase(ctx context.Context, name, database string) error {
	if err := p.mayDelete(name); err != nil {
		return err
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	if _, err := collectionsOf(ctx, client, database); err != nil {
		return err
	}
	return client.DropDatabase(ctx, database)
}

// CreateCollection creates an empty collection.
func (p *Pool) CreateCollection(ctx context.Context, name, database, collection string) error {
	if err := ValidateCollectionName(collection); err != nil {
		return err
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	existing, err := collectionsOf(ctx, client, database)
	if err != nil {
		return err
	}
	if slices.Contains(existing, collection) {
		return fmt.Errorf("%w: collection %q", ErrAlreadyExists, collection)
	}
	return client.CreateCollection(ctx, database, collection)
}

// DropCollection deletes a collection.
func (p *Pool) DropCollection(ctx context.Context, name, database, collection string) error {
	if err := p.mayDelete(name); err != nil {
		return err
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	if err := requireCollection(ctx, client, database, collection); err != nil {
		return err
	}
	return client.DropCollection(ctx, database, collection)
}

// RenameCollection renames a collection; the new name must not exist.
func (p *Pool) RenameCollection(ctx context.Context, name, database, from, to string) error {
	if err := ValidateCollectionName(to); err != nil {
		return err
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	existing, err := collectionsOf(ctx, client, database)
	if err != nil {
		return err
	}
	if !slices.Contains(existing, from) {
		return fmt.Errorf("%w: %q", ErrCollectionNotFound, from)
	}
	if slices.Contains(existing, to) {
		return fmt.Errorf("%w: collection %q", ErrAlreadyExists, to)
	}
	return client.RenameCollection(ctx, database, from, to)
}

// DeleteMatching deletes the documents matching a filter in shell syntax and
// returns how many were deleted. An empty filter is refused.
func (p *Pool) DeleteMatching(ctx context.Context, name, database, collection, filterText string) (int64, error) {
	if err := p.mayDelete(name); err != nil {
		return 0, err
	}
	if strings.TrimSpace(filterText) == "" {
		return 0, badQuery("enter a query; use drop collection to delete everything")
	}
	filter, err := query.ParseShellDocument(filterText)
	if err != nil {
		return 0, badQuery("%v", err)
	}
	if len(filter) == 0 {
		return 0, badQuery("an empty query would match every document; use drop collection instead")
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return 0, err
	}
	if err := requireCollection(ctx, client, database, collection); err != nil {
		return 0, err
	}
	deleted, err := client.DeleteMany(ctx, database, collection, filter)
	if err != nil {
		return 0, badQuery("%v", err)
	}
	return deleted, nil
}

// IndexInfo describes one index for display.
type IndexInfo struct {
	Name   string
	Keys   string
	Unique bool
	// Size is in bytes; negative when unknown.
	Size int64
}

// Indexes lists the indexes of a collection.
func (p *Pool) Indexes(ctx context.Context, name, database, collection string) ([]IndexInfo, error) {
	client, err := p.documentClient(ctx, name, database, collection)
	if err != nil {
		return nil, err
	}
	specs, sizes, err := client.ListIndexes(ctx, database, collection)
	if err != nil {
		return nil, err
	}
	infos := make([]IndexInfo, 0, len(specs))
	for _, spec := range specs {
		info := IndexInfo{Size: -1}
		info.Name, _ = spec.Lookup("name").StringValueOK()
		info.Unique, _ = spec.Lookup("unique").BooleanOK()
		if keys, ok := spec.Lookup("key").DocumentOK(); ok {
			if text, err := bson.MarshalExtJSON(keys, false, false); err == nil {
				info.Keys = string(text)
			}
		}
		if size, ok := sizes[info.Name]; ok {
			info.Size = size
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// CreateIndex creates an index from a key specification such as {name: 1}.
func (p *Pool) CreateIndex(ctx context.Context, name, database, collection, keysText string) (string, error) {
	if strings.TrimSpace(keysText) == "" {
		return "", badQuery("you forgot to enter an index")
	}
	keys, err := query.ParseShellDocument(keysText)
	if err != nil {
		return "", badQuery("%v", err)
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return "", err
	}
	if err := requireCollection(ctx, client, database, collection); err != nil {
		return "", err
	}
	created, err := client.CreateIndex(ctx, database, collection, keys)
	if err != nil {
		return "", badQuery("%v", err)
	}
	return created, nil
}

// DropIndex removes an index by name.
func (p *Pool) DropIndex(ctx context.Context, name, database, collection, index string) error {
	if err := p.mayDelete(name); err != nil {
		return err
	}
	if index == "" {
		return fmt.Errorf("%w: missing index name", ErrBadName)
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	if err := requireCollection(ctx, client, database, collection); err != nil {
		return err
	}
	if err := client.DropIndex(ctx, database, collection, index); err != nil {
		return badQuery("%v", err)
	}
	return nil
}
