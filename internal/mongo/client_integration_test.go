//go:build integration

package mongo_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	gomongo "github.com/datahelmsman/datahelmsman/internal/mongo"
	"github.com/datahelmsman/datahelmsman/internal/query"
)

const integrationTimeout = 15 * time.Second

func TestClientAgainstDevelopmentMongoDB(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	client, err := gomongo.Connect(ctx, uri)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer closeCancel()
		if closeErr := client.Close(closeCtx); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	})

	databases, err := client.ListDatabases(ctx)
	if err != nil {
		t.Fatalf("ListDatabases() error = %v", err)
	}
	if !slices.Contains(databases, "mymongo_dev") {
		t.Fatalf("ListDatabases() = %v, want mymongo_dev", databases)
	}

	collections, err := client.ListCollections(ctx, "mymongo_dev")
	if err != nil {
		t.Fatalf("ListCollections() error = %v", err)
	}
	for _, expected := range []string{"sample", "large_documents", "large_collection"} {
		if !slices.Contains(collections, expected) {
			t.Errorf("ListCollections() = %v, want %q", collections, expected)
		}
	}

	largeCollectionQuery, err := query.New(bson.D{}, bson.D{}, bson.D{{Key: "_id", Value: int32(1)}}, 3)
	if err != nil {
		t.Fatalf("query.New() error = %v", err)
	}
	documents, err := client.Find(ctx, "mymongo_dev", "large_collection", largeCollectionQuery, query.Page{})
	if err != nil {
		t.Fatalf("Find() error = %v", err)
	}
	if len(documents) != 3 {
		t.Fatalf("len(Find()) = %d, want 3", len(documents))
	}
	for index, document := range documents {
		if len(document) == 0 {
			t.Fatalf("Find()[%d] is empty raw BSON", index)
		}
		identifier, ok := document.Lookup("_id").Int32OK()
		if !ok {
			t.Fatalf("Find()[%d]._id is not a BSON int32", index)
		}
		if identifier != int32(index) {
			t.Errorf("Find()[%d]._id = %v, want %d", index, identifier, index)
		}
	}

	compoundQuery, err := query.New(
		bson.D{{Key: "active", Value: true}},
		bson.D{{Key: "_id", Value: int32(0)}, {Key: "name", Value: int32(1)}, {Key: "createdAt", Value: int32(1)}},
		bson.D{{Key: "name", Value: int32(-1)}},
		2,
	)
	if err != nil {
		t.Fatalf("query.New(compound) error = %v", err)
	}
	projected, err := client.Find(ctx, "mymongo_dev", "sample", compoundQuery, query.Page{})
	if err != nil {
		t.Fatalf("Find(compound) error = %v", err)
	}
	if len(projected) != 2 {
		t.Fatalf("len(Find(compound)) = %d, want 2", len(projected))
	}
	for index, wantName := range []string{"Grace Hopper", "Ada Lovelace"} {
		document := projected[index]
		if len(document) == 0 {
			t.Fatalf("Find(compound)[%d] is empty raw BSON", index)
		}
		if document.Lookup("_id").Type != 0 {
			t.Errorf("Find(compound)[%d] unexpectedly contains projected-out _id", index)
		}
		name, ok := document.Lookup("name").StringValueOK()
		if !ok || name != wantName {
			t.Errorf("Find(compound)[%d].name = %q, %v; want %q, true", index, name, ok, wantName)
		}
		if _, ok := document.Lookup("createdAt").DateTimeOK(); !ok {
			t.Errorf("Find(compound)[%d].createdAt is not a BSON datetime", index)
		}
		elements, err := document.Elements()
		if err != nil {
			t.Fatalf("Find(compound)[%d].Elements() error = %v", index, err)
		}
		if len(elements) != 2 {
			t.Errorf("Find(compound)[%d] has %d fields, want exactly projected name and createdAt", index, len(elements))
		}
	}
}

func TestConnectHonorsCancelledContext(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client, err := gomongo.Connect(ctx, uri)
	if client != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer closeCancel()
		_ = client.Close(closeCtx)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Connect() error = %v, want context.Canceled", err)
	}
}

func TestClientPagingAndCountsAgainstDevelopmentMongoDB(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	client, err := gomongo.Connect(ctx, uri)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer closeCancel()
		if closeErr := client.Close(closeCtx); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	})

	// A dedicated fixture collection keeps the test self-contained and
	// read-only with respect to the shared development fixtures. Fixture
	// setup uses the raw driver; the operations under test go through the
	// wrapper.
	fixtureClient, err := driver.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("fixture driver.Connect() error = %v", err)
	}
	t.Cleanup(func() {
		disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer disconnectCancel()
		if disconnectErr := fixtureClient.Disconnect(disconnectCtx); disconnectErr != nil {
			t.Errorf("fixture Disconnect() error = %v", disconnectErr)
		}
	})
	collection := fixtureClient.Database("mymongo_dev").Collection("mymongo_test_paging")
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer dropCancel()
		if dropErr := collection.Drop(dropCtx); dropErr != nil {
			t.Errorf("Drop() error = %v", dropErr)
		}
	})

	identifiers := make([]bson.ObjectID, 5)
	documents := make([]any, 5)
	for index := range documents {
		identifiers[index] = bson.NewObjectIDFromTimestamp(time.Unix(int64(index+1), 0))
		documents[index] = bson.D{
			{Key: "_id", Value: identifiers[index]},
			{Key: "kind", Value: "even"},
		}
	}
	documents[1] = bson.D{{Key: "_id", Value: identifiers[1]}, {Key: "kind", Value: "odd"}}
	documents[3] = bson.D{{Key: "_id", Value: identifiers[3]}, {Key: "kind", Value: "odd"}}
	if _, err := collection.InsertMany(ctx, documents); err != nil {
		t.Fatalf("InsertMany() error = %v", err)
	}

	pageQuery, err := query.New(bson.D{}, bson.D{}, bson.D{{Key: "_id", Value: int32(1)}}, 2)
	if err != nil {
		t.Fatal(err)
	}

	first, err := client.Find(ctx, "mymongo_dev", "mymongo_test_paging", pageQuery, query.Page{})
	if err != nil {
		t.Fatalf("Find(first page) error = %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("len(Find(first page)) = %d, want 2", len(first))
	}

	// Forward range paging bounded by the last document's _id.
	after := identifiers[1]
	ranged, err := client.Find(ctx, "mymongo_dev", "mymongo_test_paging", pageQuery, query.Page{After: &after})
	if err != nil {
		t.Fatalf("Find(range page) error = %v", err)
	}
	if len(ranged) != 2 {
		t.Fatalf("len(Find(range page)) = %d, want 2", len(ranged))
	}
	rangeID, ok := ranged[0].Lookup("_id").ObjectIDOK()
	if !ok || rangeID != identifiers[2] {
		t.Fatalf("range page first _id = %v (ok %v), want %v", rangeID, ok, identifiers[2])
	}

	// Skip paging reaches the same page when the sort forbids range paging.
	skipQuery, err := query.New(bson.D{}, bson.D{}, bson.D{{Key: "kind", Value: int32(1)}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	skipped, err := client.Find(ctx, "mymongo_dev", "mymongo_test_paging", skipQuery, query.Page{Skip: 2})
	if err != nil {
		t.Fatalf("Find(skip page) error = %v", err)
	}
	if len(skipped) != 2 {
		t.Fatalf("len(Find(skip page)) = %d, want 2", len(skipped))
	}

	estimated, err := client.EstimatedDocumentCount(ctx, "mymongo_dev", "mymongo_test_paging")
	if err != nil {
		t.Fatalf("EstimatedDocumentCount() error = %v", err)
	}
	if estimated != 5 {
		t.Fatalf("EstimatedDocumentCount() = %d, want 5", estimated)
	}

	exact, err := client.CountDocuments(ctx, "mymongo_dev", "mymongo_test_paging", bson.D{{Key: "kind", Value: "odd"}})
	if err != nil {
		t.Fatalf("CountDocuments() error = %v", err)
	}
	if exact != 2 {
		t.Fatalf("CountDocuments(kind=odd) = %d, want 2", exact)
	}
}

func TestClientWritesIndexesAndExplainAgainstDevelopmentMongoDB(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()

	client, err := gomongo.Connect(ctx, uri)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer closeCancel()
		if closeErr := client.Close(closeCtx); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	})

	fixtureClient, err := driver.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("fixture driver.Connect() error = %v", err)
	}
	t.Cleanup(func() {
		disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer disconnectCancel()
		if disconnectErr := fixtureClient.Disconnect(disconnectCtx); disconnectErr != nil {
			t.Errorf("fixture Disconnect() error = %v", disconnectErr)
		}
	})
	collection := fixtureClient.Database("mymongo_dev").Collection("mymongo_test_writes")
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer dropCancel()
		if dropErr := collection.Drop(dropCtx); dropErr != nil {
			t.Errorf("Drop() error = %v", dropErr)
		}
	})

	// Insert a document with a known _id.
	inserted := bson.Raw(mustMarshal(t, bson.D{{Key: "_id", Value: "writes-1"}, {Key: "kind", Value: "fixture"}}))
	if err := client.InsertOne(ctx, "mymongo_dev", "mymongo_test_writes", inserted); err != nil {
		t.Fatalf("InsertOne() error = %v", err)
	}

	// Replace it and verify the new content through a find.
	replacement := bson.Raw(mustMarshal(t, bson.D{{Key: "_id", Value: "writes-1"}, {Key: "kind", Value: "replaced"}}))
	if err := client.ReplaceOne(ctx, "mymongo_dev", "mymongo_test_writes", mustValue(t, "writes-1"), replacement); err != nil {
		t.Fatalf("ReplaceOne() error = %v", err)
	}
	lookupQuery, err := query.New((bson.D{{Key: "_id", Value: "writes-1"}}), bson.D{}, bson.D{{Key: "_id", Value: int32(1)}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	documents, err := client.Find(ctx, "mymongo_dev", "mymongo_test_writes", lookupQuery, query.Page{})
	if err != nil {
		t.Fatalf("Find() error = %v", err)
	}
	if len(documents) != 1 {
		t.Fatalf("Find() after replace returned %d documents, want 1", len(documents))
	}
	if kind, _ := documents[0].Lookup("kind").StringValueOK(); kind != "replaced" {
		t.Fatalf("replaced kind = %q, want replaced", kind)
	}

	// Replacing a missing _id must fail.
	missing := bson.Raw(mustMarshal(t, bson.D{{Key: "_id", Value: "writes-1"}, {Key: "kind", Value: "x"}}))
	if err := client.ReplaceOne(ctx, "mymongo_dev", "mymongo_test_writes", mustValue(t, "missing"), missing); err == nil {
		t.Fatal("ReplaceOne() with a missing _id did not fail")
	}

	// Create an index and list it with its size.
	if _, err := collection.Indexes().CreateOne(ctx, driver.IndexModel{Keys: bson.D{{Key: "kind", Value: int32(1)}}}); err != nil {
		t.Fatalf("CreateOne() error = %v", err)
	}
	specifications, sizes, err := client.ListIndexes(ctx, "mymongo_dev", "mymongo_test_writes")
	if err != nil {
		t.Fatalf("ListIndexes() error = %v", err)
	}
	if len(specifications) != 2 {
		t.Fatalf("ListIndexes() returned %d indexes, want 2", len(specifications))
	}
	if _, ok := sizes["kind_1"]; !ok {
		t.Fatalf("ListIndexes() sizes = %v, want kind_1", sizes)
	}

	// Explain the _id lookup: it must report an index scan of the _id index.
	summary, err := client.Explain(ctx, "mymongo_dev", "mymongo_test_writes", lookupQuery)
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}
	if !strings.Contains(summary, "IXSCAN") || !strings.Contains(summary, "_id_") {
		t.Fatalf("Explain() summary = %q, want an IXSCAN on _id_", summary)
	}

	// Delete the document; deleting again must fail.
	if err := client.DeleteOne(ctx, "mymongo_dev", "mymongo_test_writes", mustValue(t, "writes-1")); err != nil {
		t.Fatalf("DeleteOne() error = %v", err)
	}
	if err := client.DeleteOne(ctx, "mymongo_dev", "mymongo_test_writes", mustValue(t, "writes-1")); err == nil {
		t.Fatal("DeleteOne() of a missing document did not fail")
	}
}

func mustMarshal(t *testing.T, value any) []byte {
	t.Helper()
	data, err := bson.Marshal(value)
	if err != nil {
		t.Fatalf("bson.Marshal: %v", err)
	}
	return data
}

func mustValue(t *testing.T, value string) bson.RawValue {
	t.Helper()
	raw := mustMarshal(t, bson.D{{Key: "_id", Value: value}})
	return bson.Raw(raw).Lookup("_id")
}

func TestCopyCollectionAndDatabaseWithPrefix(t *testing.T) {
	sourceURI := os.Getenv("DATAHELMSMAN_TEST_URI")
	destinationURI := os.Getenv("DATAHELMSMAN_TEST_URI2")
	if sourceURI == "" || destinationURI == "" {
		t.Skip("DATAHELMSMAN_TEST_URI or DATAHELMSMAN_TEST_URI2 is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	source, err := gomongo.Connect(ctx, sourceURI)
	if err != nil {
		t.Fatalf("connect source: %v", err)
	}
	t.Cleanup(func() { _ = source.Close(context.Background()) })
	destination, err := gomongo.Connect(ctx, destinationURI)
	if err != nil {
		t.Fatalf("connect destination: %v", err)
	}
	t.Cleanup(func() { _ = destination.Close(context.Background()) })

	// Seed a source collection with an index on the source server.
	fixture, err := driver.Connect(options.Client().ApplyURI(sourceURI))
	if err != nil {
		t.Fatalf("connect fixture: %v", err)
	}
	t.Cleanup(func() { _ = fixture.Disconnect(context.Background()) })
	const sourceDB = "mymongo_copy_source"
	collection := fixture.Database(sourceDB).Collection("items")
	if err := collection.Drop(ctx); err != nil {
		t.Fatalf("drop source: %v", err)
	}
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{Key: "_id", Value: 1}, {Key: "name", Value: "a"}},
		bson.D{{Key: "_id", Value: 2}, {Key: "name", Value: "b"}},
	})
	if err != nil {
		t.Fatalf("seed source: %v", err)
	}
	if _, err := collection.Indexes().CreateOne(ctx, driver.IndexModel{
		Keys:    bson.D{{Key: "name", Value: int32(1)}},
		Options: options.Index().SetName("name_1"),
	}); err != nil {
		t.Fatalf("create source index: %v", err)
	}
	t.Cleanup(func() { _ = fixture.Database(sourceDB).Drop(context.Background()) })

	// A single collection copies to the prefixed destination database.
	const prefixedDB = "prefix_" + sourceDB
	_ = destinationCollection(fixture, prefixedDB).Drop(ctx)
	t.Cleanup(func() { _ = destinationCollection(fixture, prefixedDB).Drop(context.Background()) })
	var lastCopied, lastTotal int64 = -1, -1
	err = gomongo.CopyCollection(ctx, source, destination, sourceDB, prefixedDB, "items", true,
		func(copied, total int64) { lastCopied, lastTotal = copied, total })
	if err != nil {
		t.Fatalf("CopyCollection() error = %v", err)
	}
	if lastCopied != 2 || lastTotal != 2 {
		t.Fatalf("progress = %d/%d, want 2/2", lastCopied, lastTotal)
	}
	copied, err := destination.CountDocuments(ctx, prefixedDB, "items", bson.D{})
	if err != nil || copied != 2 {
		t.Fatalf("copied documents = %d, %v; want 2", copied, err)
	}
	indexes, _, err := destination.ListIndexes(ctx, prefixedDB, "items")
	if err != nil {
		t.Fatalf("ListIndexes() error = %v", err)
	}
	found := false
	for _, index := range indexes {
		if index.Lookup("name").StringValue() == "name_1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("copied indexes = %v, want name_1", indexes)
	}

	// A whole database copies to the prefixed destination database.
	if err := gomongo.CopyDatabase(ctx, source, destination, sourceDB, "full_"+sourceDB, nil, nil); err != nil {
		t.Fatalf("CopyDatabase() error = %v", err)
	}
	t.Cleanup(func() { _ = destinationCollection(fixture, "full_"+sourceDB).Drop(context.Background()) })
	names, err := destination.ListCollections(ctx, "full_"+sourceDB)
	if err != nil || len(names) != 1 || names[0] != "items" {
		t.Fatalf("copied collections = %v, %v", names, err)
	}
	copied, err = destination.CountDocuments(ctx, "full_"+sourceDB, "items", bson.D{})
	if err != nil || copied != 2 {
		t.Fatalf("copied database documents = %d, %v; want 2", copied, err)
	}
}

func TestServerStatus(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	client, err := gomongo.Connect(ctx, uri)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close(context.Background()) })
	status, err := client.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus() error = %v", err)
	}
	if version := status.Lookup("version").StringValue(); version == "" {
		t.Fatal("serverStatus has no version")
	}
}

func destinationCollection(client *driver.Client, database string) *driver.Collection {
	return client.Database(database).Collection("items")
}

// A copy that fails part-way must leave the destination as it was.
func TestCopyCollectionKeepsDestinationOnFailure(t *testing.T) {
	sourceURI := os.Getenv("DATAHELMSMAN_TEST_URI")
	destinationURI := os.Getenv("DATAHELMSMAN_TEST_URI2")
	if sourceURI == "" || destinationURI == "" {
		t.Skip("DATAHELMSMAN_TEST_URI or DATAHELMSMAN_TEST_URI2 is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	source, err := gomongo.Connect(ctx, sourceURI)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close(context.Background()) })
	destination, err := gomongo.Connect(ctx, destinationURI)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = destination.Close(context.Background()) })
	fixture, err := driver.Connect(options.Client().ApplyURI(sourceURI))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fixture.Disconnect(context.Background()) })
	destFixture, err := driver.Connect(options.Client().ApplyURI(destinationURI))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = destFixture.Disconnect(context.Background()) })

	const db = "mymongo_copy_keep"
	t.Cleanup(func() {
		_ = fixture.Database(db).Drop(context.Background())
		_ = destFixture.Database(db).Drop(context.Background())
	})
	docs := make([]any, 0, 1200)
	for i := 0; i < 1200; i++ {
		docs = append(docs, bson.D{{Key: "_id", Value: i}})
	}
	if _, err := fixture.Database(db).Collection("items").InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	if _, err := destFixture.Database(db).Collection("items").InsertOne(ctx, bson.D{{Key: "_id", Value: "keep me"}}); err != nil {
		t.Fatal(err)
	}
	// Cancel after the first batch has been written.
	cancelled, stop := context.WithCancel(ctx)
	err = gomongo.CopyCollection(cancelled, source, destination, db, db, "items", true, func(int64, int64) { stop() })
	if err == nil {
		t.Fatal("copy succeeded although it was cancelled")
	}
	n, err := destination.CountDocuments(ctx, db, "items", bson.D{{Key: "_id", Value: "keep me"}})
	if err != nil || n != 1 {
		t.Fatalf("old destination lost: %d, %v", n, err)
	}
	names, err := destination.ListCollections(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name == "items.datahelmsman_tmp" {
			t.Error("staging collection left behind")
		}
	}
}
