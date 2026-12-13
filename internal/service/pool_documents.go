package service

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/mongo"
	"github.com/datahelmsman/datahelmsman/internal/query"
)

// documentClient resolves the connection and verifies that the collection exists.
func (p *Pool) documentClient(ctx context.Context, name, database, collection string) (*mongo.Client, error) {
	client, err := p.client(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := requireCollection(ctx, client, database, collection); err != nil {
		return nil, err
	}
	return client, nil
}

func findByID(ctx context.Context, client *mongo.Client, database, collection, idText string) (bson.Raw, error) {
	id, err := ParseDocumentID(idText)
	if err != nil {
		return nil, err
	}
	lookup, err := query.New(bson.D{{Key: "_id", Value: id}}, bson.D{}, bson.D{}, 1)
	if err != nil {
		return nil, fmt.Errorf("build lookup: %w", err)
	}
	documents, err := client.Find(ctx, database, collection, lookup, query.Page{})
	if err != nil {
		return nil, err
	}
	if len(documents) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrDocumentNotFound, idText)
	}
	return documents[0], nil
}

// Document returns the document identified by idText (see ParseDocumentID).
func (p *Pool) Document(ctx context.Context, name, database, collection, idText string) (bson.Raw, error) {
	client, err := p.documentClient(ctx, name, database, collection)
	if err != nil {
		return nil, err
	}
	return findByID(ctx, client, database, collection, idText)
}

// AddDocument inserts the document written in shell syntax.
func (p *Pool) AddDocument(ctx context.Context, name, database, collection, text string) error {
	document, err := ParseEdit(text, FormatShell)
	if err != nil {
		return err
	}
	client, err := p.writableDocumentClient(ctx, name, database, collection)
	if err != nil {
		return err
	}
	if err := client.InsertOne(ctx, database, collection, document); err != nil {
		return badDocument("%v", err)
	}
	return nil
}

// UpdateDocument replaces the stored document with the edited text. The _id
// of the stored document is kept; an edited _id is rejected.
func (p *Pool) UpdateDocument(ctx context.Context, name, database, collection, idText, text, format string) error {
	edited, err := ParseEdit(text, format)
	if err != nil {
		return err
	}
	client, err := p.writableDocumentClient(ctx, name, database, collection)
	if err != nil {
		return err
	}
	original, err := findByID(ctx, client, database, collection, idText)
	if err != nil {
		return err
	}
	replacement, err := withID(edited, original)
	if err != nil {
		return err
	}
	if err := client.ReplaceOne(ctx, database, collection, original.Lookup("_id"), replacement); err != nil {
		return badDocument("%v", err)
	}
	return nil
}

// DeleteDocument deletes the document identified by idText.
func (p *Pool) DeleteDocument(ctx context.Context, name, database, collection, idText string) error {
	client, err := p.writableDocumentClient(ctx, name, database, collection)
	if err != nil {
		return err
	}
	original, err := findByID(ctx, client, database, collection, idText)
	if err != nil {
		return err
	}
	return client.DeleteOne(ctx, database, collection, original.Lookup("_id"))
}

// writableDocumentClient is documentClient for operations that change data.
func (p *Pool) writableDocumentClient(ctx context.Context, name, database, collection string) (*mongo.Client, error) {
	if p.connection(name).ReadOnly {
		return nil, fmt.Errorf("%w: %q", ErrReadOnlyConnection, name)
	}
	return p.documentClient(ctx, name, database, collection)
}
