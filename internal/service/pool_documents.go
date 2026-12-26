package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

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

// ErrConflict reports that the document changed after the editor opened it.
var ErrConflict = errors.New("the document was changed by someone else since you opened it")

// Revision identifies the exact content of a document. The edit form carries
// it, and a save only goes through when the stored document still has it.
func Revision(document bson.Raw) string {
	sum := sha256.Sum256(document)
	return hex.EncodeToString(sum[:])
}

// lockCollection serialises read-compare-write cycles on one collection of
// this process, so two users saving at once cannot both pass the revision
// check. Writers outside this application are not covered; MongoDB offers no
// compare-and-replace on a content hash without transactions.
func (p *Pool) lockCollection(name, database, collection string) func() {
	key := name + "\x00" + database + "\x00" + collection
	p.mu.Lock()
	if p.collectionLocks == nil {
		p.collectionLocks = make(map[string]*collectionLock)
	}
	lock, ok := p.collectionLocks[key]
	if !ok {
		lock = &collectionLock{}
		p.collectionLocks[key] = lock
	}
	lock.users++
	p.mu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		p.mu.Lock()
		// Forget the lock when nobody holds or waits for it, so the table
		// does not grow with every collection ever edited.
		if lock.users--; lock.users == 0 && p.collectionLocks[key] == lock {
			delete(p.collectionLocks, key)
		}
		p.mu.Unlock()
	}
}

// collectionLock is a mutex with a count of those holding or waiting for it.
type collectionLock struct {
	mu    sync.Mutex
	users int
}

// UpdateDocument replaces the stored document with the edited text. The _id
// of the stored document is kept; an edited _id is rejected. revision is the
// Revision of the document as the editor loaded it; if the stored document
// differs the save is refused with ErrConflict.
func (p *Pool) UpdateDocument(ctx context.Context, name, database, collection, idText, text, format, revision string) error {
	if revision == "" {
		return badDocument("the form is out of date; reload the document")
	}
	edited, err := ParseEdit(text, format)
	if err != nil {
		return err
	}
	client, err := p.writableDocumentClient(ctx, name, database, collection)
	if err != nil {
		return err
	}
	defer p.lockCollection(name, database, collection)()
	original, err := findByID(ctx, client, database, collection, idText)
	if err != nil {
		return err
	}
	if Revision(original) != revision {
		return ErrConflict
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
	if err := p.mayDelete(name); err != nil {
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
	return client.DeleteOne(ctx, database, collection, original.Lookup("_id"))
}

// writableDocumentClient is documentClient for operations that change data.
func (p *Pool) writableDocumentClient(ctx context.Context, name, database, collection string) (*mongo.Client, error) {
	if err := p.mayWrite(name); err != nil {
		return nil, err
	}
	return p.documentClient(ctx, name, database, collection)
}
