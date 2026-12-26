//go:build integration

package service_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/query"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
)

const testDB = "mymongo_service_test"

// fixture creates a collection with four ordered documents, like the
// mongo-express test setup, and returns a pool connected to the same server.
func fixture(t *testing.T) (*service.Pool, *driver.Collection) {
	t.Helper()
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := driver.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = raw.Database(testDB).Drop(context.Background())
		_ = raw.Disconnect(context.Background())
	})
	collection := raw.Database(testDB).Collection("items")
	if err := collection.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	var documents []any
	for i := int32(1); i <= 4; i++ {
		documents = append(documents, bson.D{{Key: "testItem", Value: i}})
	}
	if _, err := collection.InsertMany(ctx, documents); err != nil {
		t.Fatal(err)
	}
	pool := service.NewPool([]config.Connection{{Name: "t", URI: uri}}, 3)
	t.Cleanup(func() { _ = pool.Close(context.Background()) })
	return pool, collection
}

func testItems(t *testing.T, result service.DocumentsResult) []int32 {
	t.Helper()
	var items []int32
	for _, document := range result.Items {
		items = append(items, document.Lookup("testItem").Int32())
	}
	return items
}

func TestDocumentsAgainstRealMongo(t *testing.T) {
	pool, collection := fixture(t)
	ctx := context.Background()

	t.Run("no query pages with the page size", func(t *testing.T) {
		result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{})
		if err != nil || len(result.Items) != 3 || result.Count != 4 || result.Limit != 3 {
			t.Fatalf("result = %+v, %v", result, err)
		}
		next, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Skip: 3})
		if err != nil || len(next.Items) != 1 {
			t.Fatalf("second page = %+v, %v", next, err)
		}
	})
	t.Run("shell query with unquoted keys", func(t *testing.T) {
		result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Query: "{testItem:1}"})
		if err != nil || len(result.Items) != 1 || result.Count != 1 {
			t.Fatalf("result = %+v, %v", result, err)
		}
	})
	t.Run("sort descending", func(t *testing.T) {
		result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Sort: bson.D{{Key: "testItem", Value: int32(-1)}}})
		if err != nil || len(testItems(t, result)) != 3 || testItems(t, result)[0] != 4 {
			t.Fatalf("items = %v, %v", testItems(t, result), err)
		}
	})
	t.Run("projection", func(t *testing.T) {
		result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Projection: "{_id: 0}"})
		if err != nil {
			t.Fatal(err)
		}
		if _, lookupErr := result.Items[0].LookupErr("_id"); lookupErr == nil {
			t.Fatal("_id was not projected away")
		}
	})
	t.Run("aggregate pipeline with count and paging", func(t *testing.T) {
		for _, text := range []string{"", "[]"} {
			result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Aggregate: true, Query: text})
			if err != nil || len(result.Items) != 3 || result.Count != 4 {
				t.Fatalf("aggregate %q = %+v, %v", text, result, err)
			}
		}
		result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Aggregate: true, Query: "[{$match:{testItem:{$gte:2}}}]", Skip: 2, Sort: bson.D{{Key: "testItem", Value: int32(1)}}})
		if err != nil || result.Count != 3 || len(result.Items) != 1 || testItems(t, result)[0] != 4 {
			t.Fatalf("pipeline = %+v (%v), %v", result, testItems(t, result), err)
		}
		empty, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Aggregate: true, Query: "[{$match:{testItem:99}}]"})
		if err != nil || empty.Count != 0 || len(empty.Items) != 0 {
			t.Fatalf("empty pipeline = %+v, %v", empty, err)
		}
	})
	t.Run("string search also finds the typed value", func(t *testing.T) {
		id := bson.NewObjectID()
		uuid, _ := query.ParseUUID("12345678-1234-1234-1234-123456789abc")
		docs := []any{
			bson.D{{Key: "probe", Value: "objectid-typed"}, {Key: "ref", Value: id}},
			bson.D{{Key: "probe", Value: "objectid-string"}, {Key: "ref", Value: id.Hex()}},
			bson.D{{Key: "probe", Value: "uuid-typed"}, {Key: "uid", Value: uuid}},
			bson.D{{Key: "probe", Value: "uuid-string"}, {Key: "uid", Value: "12345678-1234-1234-1234-123456789abc"}},
			bson.D{{Key: "probe", Value: "bool-typed"}, {Key: "flag", Value: true}},
			bson.D{{Key: "probe", Value: "bool-string"}, {Key: "flag", Value: "true"}},
		}
		if _, err := collection.InsertMany(ctx, docs); err != nil {
			t.Fatal(err)
		}
		for _, search := range []struct {
			key, value string
			want       int64
		}{
			{"ref", id.Hex(), 2}, {"uid", "12345678-1234-1234-1234-123456789abc", 2},
			{"flag", "true", 2}, {"probe", "bool-string", 1},
		} {
			result, err := pool.Documents(ctx, "t", testDB, "items", service.DocumentsRequest{Key: search.key, Value: search.value, Type: "S"})
			if err != nil || result.Count != search.want {
				t.Errorf("search %s=%s: count = %d, %v; want %d", search.key, search.value, result.Count, err, search.want)
			}
		}
	})
	t.Run("bad queries are reported as ErrBadQuery", func(t *testing.T) {
		for _, request := range []service.DocumentsRequest{
			{Query: "{testItem:"}, {Query: "{$badOperator: 1}"}, {Aggregate: true, Query: "[{$nope: {}}]"},
		} {
			if _, err := pool.Documents(ctx, "t", testDB, "items", request); !errors.Is(err, service.ErrBadQuery) {
				t.Errorf("Documents(%+v) error = %v, want ErrBadQuery", request, err)
			}
		}
	})
	t.Run("missing database and collection", func(t *testing.T) {
		if _, err := pool.Documents(ctx, "t", "does_not_exist_db", "items", service.DocumentsRequest{}); !errors.Is(err, service.ErrDatabaseNotFound) {
			t.Errorf("missing database error = %v", err)
		}
		if _, err := pool.Documents(ctx, "t", testDB, "nope", service.DocumentsRequest{}); !errors.Is(err, service.ErrCollectionNotFound) {
			t.Errorf("missing collection error = %v", err)
		}
		if _, err := pool.Documents(ctx, "other", testDB, "items", service.DocumentsRequest{}); !errors.Is(err, service.ErrUnknownConnection) {
			t.Errorf("unknown connection error = %v", err)
		}
	})
	t.Run("healthy", func(t *testing.T) {
		if err := pool.Healthy(ctx); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditRoundTripAgainstRealMongo(t *testing.T) {
	pool, collection := fixture(t)
	ctx := context.Background()
	decimal, _ := bson.ParseDecimal128("12.50")
	id := bson.NewObjectID()
	stored, err := bson.Marshal(bson.D{
		{Key: "_id", Value: id},
		{Key: "z_first", Value: int32(1)},
		{Key: "i32", Value: int32(7)}, {Key: "i64", Value: int64(7)}, {Key: "double", Value: float64(7)},
		{Key: "decimal", Value: decimal},
		{Key: "date", Value: bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 3, 4, 5, 6_000_000, time.UTC))},
		{Key: "oid", Value: bson.NewObjectID()},
		{Key: "nested", Value: bson.A{int32(1), bson.A{int64(2), bson.D{{Key: "b", Value: "x"}, {Key: "a", Value: nil}}}}},
		{Key: "sym", Value: bson.Symbol("legacy")},
		{Key: "a_last", Value: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collection.InsertOne(ctx, bson.Raw(stored)); err != nil {
		t.Fatal(err)
	}
	reload := func() bson.Raw {
		t.Helper()
		raw, err := collection.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Raw()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	idText, err := service.DocumentID(bson.Raw(stored))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("saving unchanged text leaves the stored bytes identical", func(t *testing.T) {
		document, err := pool.Document(ctx, "t", testDB, "items", idText)
		if err != nil {
			t.Fatal(err)
		}
		text, format, err := service.EditText(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := pool.UpdateDocument(ctx, "t", testDB, "items", idText, text, format, service.Revision(document)); err != nil {
			t.Fatalf("UpdateDocument() = %v\n%s", err, text)
		}
		if after := reload(); !bytes.Equal(after, stored) {
			t.Fatalf("stored document changed\nbefore %v\nafter  %v", bson.Raw(stored), after)
		}
	})
	t.Run("editing one value changes only that value", func(t *testing.T) {
		document, _ := pool.Document(ctx, "t", testDB, "items", idText)
		text, format, _ := service.EditText(document)
		edited := strings.Replace(text, "i32: 7", "i32: 8", 1)
		if format != service.FormatEJSON && edited == text {
			t.Fatal("test text did not contain i32: 7")
		}
		if format == service.FormatEJSON {
			edited = strings.Replace(text, `"$numberInt": "7"`, `"$numberInt": "8"`, 1)
		}
		if err := pool.UpdateDocument(ctx, "t", testDB, "items", idText, edited, format, service.Revision(document)); err != nil {
			t.Fatal(err)
		}
		after := reload()
		if after.Lookup("i32").Int32() != 8 || after.Lookup("i64").Int64() != 7 || after.Lookup("double").Double() != 7 {
			t.Fatalf("types or values drifted: %v", after)
		}
	})
	t.Run("an edited _id is rejected and nothing is written", func(t *testing.T) {
		before := reload()
		current, _ := pool.Document(ctx, "t", testDB, "items", idText)
		err := pool.UpdateDocument(ctx, "t", testDB, "items", idText, `{_id: 5, x: 1}`, service.FormatShell, service.Revision(current))
		if !errors.Is(err, service.ErrBadDocument) || !bytes.Equal(reload(), before) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("add, view by id and delete", func(t *testing.T) {
		if err := pool.AddDocument(ctx, "t", testDB, "items", `{_id: NumberLong(42), probe: "added"}`); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{`{"$numberLong":"42"}`, "42"} { // hand-written ids match numerically
			document, err := pool.Document(ctx, "t", testDB, "items", text)
			if err != nil || document.Lookup("_id").Int64() != 42 {
				t.Fatalf("Document(%q) = %v, %v", text, document, err)
			}
		}
		if err := pool.AddDocument(ctx, "t", testDB, "items", `{_id: NumberLong(42)}`); !errors.Is(err, service.ErrBadDocument) {
			t.Fatalf("duplicate key error = %v", err)
		}
		if err := pool.DeleteDocument(ctx, "t", testDB, "items", `{"$numberLong":"42"}`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Document(ctx, "t", testDB, "items", "42"); !errors.Is(err, service.ErrDocumentNotFound) {
			t.Fatalf("after delete error = %v", err)
		}
	})
}

// secondURI is a second MongoDB server for copy tests.
func secondURI(t *testing.T) string {
	t.Helper()
	uri := os.Getenv("DATAHELMSMAN_TEST_URI_2")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI_2 is not set")
	}
	return uri
}

func waitForTask(t *testing.T, pool *service.Pool, id int) tasks.Task {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		for _, task := range pool.Tasks(service.Principal{Admin: true}) {
			if task.ID == id && task.State != tasks.Running {
				return task
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("task did not finish")
	return tasks.Task{}
}

func TestAdministrationAgainstRealMongo(t *testing.T) {
	pool, _ := fixture(t)
	ctx := context.Background()
	const database = "mymongo_admin_test"
	t.Cleanup(func() { _ = pool.DropDatabase(context.Background(), "t", database) })

	if err := pool.CreateDatabase(ctx, "t", database, "first"); err != nil {
		t.Fatal(err)
	}
	if err := pool.CreateDatabase(ctx, "t", database, "first"); !errors.Is(err, service.ErrAlreadyExists) {
		t.Fatalf("duplicate database error = %v", err)
	}
	if err := pool.CreateDatabase(ctx, "t", "bad name", ""); !errors.Is(err, service.ErrBadName) {
		t.Fatalf("bad name error = %v", err)
	}
	if err := pool.CreateCollection(ctx, "t", database, "second"); err != nil {
		t.Fatal(err)
	}
	if err := pool.CreateCollection(ctx, "t", database, "second"); !errors.Is(err, service.ErrAlreadyExists) {
		t.Fatalf("duplicate collection error = %v", err)
	}
	if err := pool.RenameCollection(ctx, "t", database, "second", "first"); !errors.Is(err, service.ErrAlreadyExists) {
		t.Fatalf("rename onto existing error = %v", err)
	}
	if err := pool.RenameCollection(ctx, "t", database, "second", "renamed"); err != nil {
		t.Fatal(err)
	}
	names, err := pool.Collections(ctx, "t", database)
	if err != nil || !reflect.DeepEqual(names, []string{"first", "renamed"}) {
		t.Fatalf("collections = %v, %v", names, err)
	}

	for _, doc := range []string{`{_id: 1, kind: "a"}`, `{_id: 2, kind: "b"}`, `{_id: 3, kind: "a"}`} {
		if err := pool.AddDocument(ctx, "t", database, "first", doc); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.DeleteMatching(ctx, "t", database, "first", `{}`); !errors.Is(err, service.ErrBadQuery) {
		t.Fatalf("empty filter error = %v", err)
	}
	if _, err := pool.DeleteMatching(ctx, "t", database, "first", ""); !errors.Is(err, service.ErrBadQuery) {
		t.Fatalf("blank filter error = %v", err)
	}
	if deleted, err := pool.DeleteMatching(ctx, "t", database, "first", `{kind: "a"}`); err != nil || deleted != 2 {
		t.Fatalf("deleted = %d, %v", deleted, err)
	}

	name, err := pool.CreateIndex(ctx, "t", database, "first", `{kind: 1}`)
	if err != nil || name != "kind_1" {
		t.Fatalf("index = %q, %v", name, err)
	}
	indexes, err := pool.Indexes(ctx, "t", database, "first")
	if err != nil || len(indexes) != 2 || indexes[1].Name != "kind_1" || !strings.Contains(indexes[1].Keys, "kind") {
		t.Fatalf("indexes = %+v, %v", indexes, err)
	}
	if _, err := pool.CreateIndex(ctx, "t", database, "first", `{`); !errors.Is(err, service.ErrBadQuery) {
		t.Fatalf("bad index error = %v", err)
	}
	if err := pool.DropIndex(ctx, "t", database, "first", "kind_1"); err != nil {
		t.Fatal(err)
	}
	if err := pool.DropCollection(ctx, "t", database, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := pool.DropCollection(ctx, "t", database, "renamed"); !errors.Is(err, service.ErrCollectionNotFound) {
		t.Fatalf("second drop error = %v", err)
	}
	if err := pool.DropDatabase(ctx, "t", database); err != nil {
		t.Fatal(err)
	}
	if err := pool.DropDatabase(ctx, "t", database); !errors.Is(err, service.ErrDatabaseNotFound) {
		t.Fatalf("second drop database error = %v", err)
	}
}

func TestReadOnlyConnectionRefusesWrites(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}
	pool := service.NewPool([]config.Connection{{Name: "ro", URI: uri, ReadOnly: true}}, 10)
	t.Cleanup(func() { _ = pool.Close(context.Background()) })
	ctx := context.Background()
	checks := map[string]error{
		"add":    pool.AddDocument(ctx, "ro", testDB, "items", `{a:1}`),
		"update": pool.UpdateDocument(ctx, "ro", testDB, "items", "1", `{a:1}`, "shell", "rev"),
		"delete": pool.DeleteDocument(ctx, "ro", testDB, "items", "1"),
		"create": pool.CreateCollection(ctx, "ro", testDB, "x"),
		"drop":   pool.DropDatabase(ctx, "ro", testDB),
	}
	_, checks["index"] = pool.CreateIndex(ctx, "ro", testDB, "items", `{a:1}`)
	_, checks["copy"] = pool.StartCopy(ctx, service.CopyRequest{SourceConn: "ro", SourceDB: testDB, DestConn: "ro", DestDB: "other"})
	for name, err := range checks {
		if !errors.Is(err, service.ErrReadOnlyConnection) {
			t.Errorf("%s error = %v, want ErrReadOnlyConnection", name, err)
		}
	}
}

func TestCopyBetweenServers(t *testing.T) {
	first, collection := fixture(t)
	uri2 := secondURI(t)
	ctx := context.Background()
	if _, err := collection.Indexes().CreateOne(ctx, driver.IndexModel{Keys: bson.D{{Key: "testItem", Value: 1}}, Options: options.Index().SetUnique(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := collection.InsertOne(ctx, bson.D{{Key: "_id", Value: int64(7)}, {Key: "sym", Value: bson.Symbol("legacy")}, {Key: "d", Value: float64(7)}}); err != nil {
		t.Fatal(err)
	}

	pool := service.NewPool([]config.Connection{
		{Name: "one", URI: os.Getenv("DATAHELMSMAN_TEST_URI")}, {Name: "two", URI: uri2}, {Name: "two-again", URI: uri2},
	}, 10)
	t.Cleanup(func() { _ = pool.Close(context.Background()) })
	_ = first
	const destination = "mymongo_copy_target"
	t.Cleanup(func() { _ = pool.DropDatabase(context.Background(), "two", destination) })

	t.Run("same server and database is refused before anything is dropped", func(t *testing.T) {
		for _, request := range []service.CopyRequest{
			{SourceConn: "one", SourceDB: testDB, DestConn: "one", DestDB: testDB, Collection: "items", Overwrite: true},
			{SourceConn: "two", SourceDB: testDB, DestConn: "two-again", DestDB: testDB, Overwrite: true},
		} {
			if _, err := pool.StartCopy(ctx, request); !errors.Is(err, service.ErrSameTarget) {
				t.Errorf("StartCopy(%+v) error = %v, want ErrSameTarget", request, err)
			}
		}
		if n, err := collection.CountDocuments(ctx, bson.D{}); err != nil || n != 5 {
			t.Fatalf("source has %d documents, %v", n, err)
		}
	})
	t.Run("copy a collection exactly, with indexes", func(t *testing.T) {
		id, err := pool.StartCopy(ctx, service.CopyRequest{SourceConn: "one", SourceDB: testDB, Collection: "items", DestConn: "two", DestDB: destination})
		if err != nil {
			t.Fatal(err)
		}
		if task := waitForTask(t, pool, id); task.State != tasks.Done || task.Copied != 5 || task.Total != 5 {
			t.Fatalf("task = %+v", task)
		}
		want, _ := pool.Documents(ctx, "one", testDB, "items", service.DocumentsRequest{Sort: bson.D{{Key: "_id", Value: int32(1)}}})
		got, err := pool.Documents(ctx, "two", destination, "items", service.DocumentsRequest{Sort: bson.D{{Key: "_id", Value: int32(1)}}})
		if err != nil || got.Count != 5 || len(got.Items) != len(want.Items) {
			t.Fatalf("destination = %+v, %v", got, err)
		}
		for index := range want.Items {
			if !bytes.Equal(got.Items[index], want.Items[index]) {
				t.Fatalf("document %d differs\nsource %v\ncopy   %v", index, want.Items[index], got.Items[index])
			}
		}
		indexes, err := pool.Indexes(ctx, "two", destination, "items")
		if err != nil || len(indexes) != 2 || !indexes[1].Unique {
			t.Fatalf("copied indexes = %+v, %v", indexes, err)
		}
	})
	t.Run("existing target needs overwrite", func(t *testing.T) {
		request := service.CopyRequest{SourceConn: "one", SourceDB: testDB, DestConn: "two", DestDB: destination}
		if _, err := pool.StartCopy(ctx, request); !errors.Is(err, service.ErrAlreadyExists) {
			t.Fatalf("error = %v, want ErrAlreadyExists", err)
		}
		request.Overwrite = true
		id, err := pool.StartCopy(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		if task := waitForTask(t, pool, id); task.State != tasks.Done {
			t.Fatalf("task = %+v", task)
		}
	})
	t.Run("no-delete copies only where nothing is replaced", func(t *testing.T) {
		pool.SetLimits(false, true)
		defer pool.SetLimits(false, false)
		request := service.CopyRequest{SourceConn: "one", SourceDB: testDB, Collection: "items", DestConn: "two", DestDB: destination, Overwrite: true}
		if _, err := pool.StartCopy(ctx, request); !errors.Is(err, service.ErrNoDelete) {
			t.Fatalf("error = %v, want ErrNoDelete", err)
		}
		if err := collection.Database().CreateCollection(ctx, "fresh"); err != nil {
			t.Fatal(err)
		}
		request.Collection = "fresh"
		id, err := pool.StartCopy(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		if task := waitForTask(t, pool, id); task.State != tasks.Done {
			t.Fatalf("task = %+v", task)
		}
	})
	t.Run("unknown source database", func(t *testing.T) {
		if _, err := pool.StartCopy(ctx, service.CopyRequest{SourceConn: "one", SourceDB: "no_such_db", DestConn: "two", DestDB: destination}); !errors.Is(err, service.ErrDatabaseNotFound) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("a task can be cancelled", func(t *testing.T) {
		big := make([]any, 5000)
		for index := range big {
			big[index] = bson.D{{Key: "n", Value: int32(index)}, {Key: "pad", Value: strings.Repeat("x", 2000)}}
		}
		if _, err := collection.Database().Collection("big").InsertMany(ctx, big); err != nil {
			t.Fatal(err)
		}
		id, err := pool.StartCopy(ctx, service.CopyRequest{SourceConn: "one", SourceDB: testDB, Collection: "big", DestConn: "two", DestDB: destination})
		if err != nil {
			t.Fatal(err)
		}
		pool.CancelTask(service.Principal{Admin: true}, id)
		if task := waitForTask(t, pool, id); task.State != tasks.Cancelled {
			t.Fatalf("task = %+v", task)
		}
	})
}

func TestExportImportRoundTripAgainstRealMongo(t *testing.T) {
	pool, collection := fixture(t)
	ctx := context.Background()
	decimal, _ := bson.ParseDecimal128("12.50")
	if _, err := collection.InsertMany(ctx, []any{
		bson.D{{Key: "_id", Value: int64(100)}, {Key: "i32", Value: int32(1)}, {Key: "i64", Value: int64(1)}, {Key: "dbl", Value: float64(1)}, {Key: "dec", Value: decimal},
			{Key: "date", Value: bson.NewDateTimeFromTime(time.Date(2025, 1, 2, 3, 4, 5, 6_000_000, time.UTC))}, {Key: "oid", Value: bson.NewObjectID()},
			{Key: "nested", Value: bson.A{int32(1), bson.D{{Key: "b", Value: int64(2)}}}}},
	}); err != nil {
		t.Fatal(err)
	}

	collect := func(request service.DocumentsRequest, canonical bool) ([]bson.Raw, string) {
		t.Helper()
		var documents []bson.Raw
		var lines strings.Builder
		err := pool.Export(ctx, "t", testDB, "items", request, func(document bson.Raw) error {
			documents = append(documents, append(bson.Raw(nil), document...))
			line, err := bson.MarshalExtJSON(document, canonical, false)
			lines.Write(line)
			lines.WriteByte('\n')
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return documents, lines.String()
	}

	t.Run("export covers all matches, not one page", func(t *testing.T) {
		all, _ := collect(service.DocumentsRequest{Sort: bson.D{{Key: "_id", Value: int32(1)}}}, true)
		if len(all) != 5 { // four fixture documents plus the one inserted above; page size is 3
			t.Fatalf("exported %d documents, want 5", len(all))
		}
		one, _ := collect(service.DocumentsRequest{Query: "{testItem: 2}"}, true)
		if len(one) != 1 {
			t.Fatalf("filtered export = %d", len(one))
		}
		piped, _ := collect(service.DocumentsRequest{Aggregate: true, Query: "[{$match: {testItem: {$gte: 3}}}]", Sort: bson.D{{Key: "testItem", Value: int32(-1)}}, Projection: "{_id: 0}"}, true)
		if len(piped) != 2 || piped[0].Lookup("testItem").Int32() != 4 {
			t.Fatalf("pipeline export = %v", piped)
		}
		if _, err := piped[0].LookupErr("_id"); err == nil {
			t.Fatal("projection not applied")
		}
	})
	t.Run("canonical export re-imports byte-identically", func(t *testing.T) {
		original, text := collect(service.DocumentsRequest{Sort: bson.D{{Key: "_id", Value: int32(1)}}}, true)
		const target = "items_copy"
		if err := pool.CreateCollection(ctx, "t", testDB, target); err != nil {
			t.Fatal(err)
		}
		inserted, err := pool.Import(ctx, "t", testDB, target, []byte(text))
		if err != nil || inserted != len(original) {
			t.Fatalf("Import() = %d, %v", inserted, err)
		}
		copied, err := collection.Database().Collection(target).Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
		if err != nil {
			t.Fatal(err)
		}
		var got []bson.Raw
		if err := copied.All(ctx, &got); err != nil {
			t.Fatal(err)
		}
		for index := range original {
			if !bytes.Equal(got[index], original[index]) {
				t.Fatalf("document %d differs after export+import\nbefore %v\nafter  %v", index, original[index], got[index])
			}
		}
	})
	t.Run("array form imports too, and a damaged file imports nothing", func(t *testing.T) {
		if err := pool.CreateCollection(ctx, "t", testDB, "items_array"); err != nil {
			t.Fatal(err)
		}
		if n, err := pool.Import(ctx, "t", testDB, "items_array", []byte(`[{"a":1},{"a":2}]`)); err != nil || n != 2 {
			t.Fatalf("array import = %d, %v", n, err)
		}
		if n, err := pool.Import(ctx, "t", testDB, "items_array", []byte("{\"a\":3}\n{\"a\":")); !errors.Is(err, service.ErrBadDocument) || n != 0 {
			t.Fatalf("damaged import = %d, %v", n, err)
		}
		if count, _ := collection.Database().Collection("items_array").CountDocuments(ctx, bson.D{}); count != 2 {
			t.Fatalf("collection has %d documents, want 2", count)
		}
	})
	t.Run("duplicate keys stop the import and say how far it got", func(t *testing.T) {
		_, err := pool.Import(ctx, "t", testDB, "items", []byte(`{"_id": {"$numberLong": "100"}}`))
		if !errors.Is(err, service.ErrBadDocument) || !strings.Contains(err.Error(), "import stopped") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("bad export queries are ErrBadQuery", func(t *testing.T) {
		err := pool.Export(ctx, "t", testDB, "items", service.DocumentsRequest{Query: "{"}, func(bson.Raw) error { return nil })
		if !errors.Is(err, service.ErrBadQuery) {
			t.Fatalf("error = %v", err)
		}
		err = pool.Export(ctx, "t", testDB, "nope", service.DocumentsRequest{}, func(bson.Raw) error { return nil })
		if !errors.Is(err, service.ErrCollectionNotFound) {
			t.Fatalf("missing collection error = %v", err)
		}
	})
}

func TestTasksAreVisibleToTheirOwnerAndAdminsOnly(t *testing.T) {
	pool, _ := fixture(t)
	second := secondURI(t)
	pool2 := service.NewPool([]config.Connection{{Name: "a", URI: os.Getenv("DATAHELMSMAN_TEST_URI")}, {Name: "b", URI: second}}, 10)
	t.Cleanup(func() { _ = pool2.Close(context.Background()) })
	_ = pool
	id, err := pool2.StartCopy(context.Background(), service.CopyRequest{SourceConn: "a", SourceDB: testDB, Collection: "items", DestConn: "b", DestDB: testDB + "_owned", Owner: "alice", Overwrite: true})
	t.Cleanup(func() {
		if raw, err := driver.Connect(options.Client().ApplyURI(second)); err == nil {
			_ = raw.Database(testDB + "_owned").Drop(context.Background())
			_ = raw.Disconnect(context.Background())
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForTask(t, pool2, id)
	alice, bob, root := service.Principal{ID: "alice"}, service.Principal{ID: "bob"}, service.Principal{ID: "root", Admin: true}
	if len(pool2.Tasks(alice)) != 1 || len(pool2.Tasks(bob)) != 0 || len(pool2.Tasks(root)) != 1 {
		t.Errorf("visibility: alice=%d bob=%d admin=%d", len(pool2.Tasks(alice)), len(pool2.Tasks(bob)), len(pool2.Tasks(root)))
	}
	if pool2.CancelTask(bob, id) {
		t.Error("bob cancelled alice's task")
	}
}

func TestConcurrentEditsAreDetected(t *testing.T) {
	pool, collection := fixture(t)
	ctx := context.Background()
	inserted, err := collection.InsertOne(ctx, bson.D{{Key: "counter", Value: int32(0)}})
	if err != nil {
		t.Fatal(err)
	}
	idText := `{"$oid":"` + inserted.InsertedID.(bson.ObjectID).Hex() + `"}`
	opened, err := pool.Document(ctx, "t", testDB, "items", idText)
	if err != nil {
		t.Fatal(err)
	}
	revision := service.Revision(opened)
	if revision != service.Revision(opened) || len(revision) != 64 {
		t.Fatalf("revision = %q", revision)
	}

	if err := pool.UpdateDocument(ctx, "t", testDB, "items", idText, `{counter: 1}`, service.FormatShell, ""); !errors.Is(err, service.ErrBadDocument) {
		t.Errorf("missing revision = %v", err)
	}
	if err := pool.UpdateDocument(ctx, "t", testDB, "items", idText, `{counter: 1}`, service.FormatShell, revision); err != nil {
		t.Fatalf("first save: %v", err)
	}
	// A second editor still holds the old revision.
	if err := pool.UpdateDocument(ctx, "t", testDB, "items", idText, `{counter: 2}`, service.FormatShell, revision); !errors.Is(err, service.ErrConflict) {
		t.Fatalf("stale save = %v, want ErrConflict", err)
	}
	var stored bson.Raw
	stored, _ = collection.FindOne(ctx, bson.D{{Key: "_id", Value: inserted.InsertedID}}).Raw()
	if stored.Lookup("counter").Int32() != 1 {
		t.Errorf("stale save overwrote the document: %v", stored)
	}

	// Many editors holding the same revision: exactly one wins.
	current, _ := pool.Document(ctx, "t", testDB, "items", idText)
	shared := service.Revision(current)
	results := make(chan error, 8)
	for i := range 8 {
		go func() {
			results <- pool.UpdateDocument(ctx, "t", testDB, "items", idText, fmt.Sprintf("{counter: %d}", 100+i), service.FormatShell, shared)
		}()
	}
	wins, conflicts := 0, 0
	for range 8 {
		switch err := <-results; {
		case err == nil:
			wins++
		case errors.Is(err, service.ErrConflict):
			conflicts++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if wins != 1 || conflicts != 7 {
		t.Errorf("wins = %d, conflicts = %d, want 1 and 7", wins, conflicts)
	}
}

func TestPipelinePreviewAgainstRealMongo(t *testing.T) {
	pool, _ := fixture(t)
	ctx := context.Background()
	run, err := pool.PreviewPipeline(ctx, "t", testDB, "items", []service.PipelineStage{
		{Op: "$match", Body: `{testItem: {$gte: 2}}`, Enabled: true},
		{Op: "$sort", Body: `{testItem: -1}`, Enabled: false},
		{Op: "$group", Body: `{_id: null, total: {$sum: "$testItem"}, n: {$count: {}}}`, Enabled: true},
		{Op: "$project", Body: `{_id: 0, total: 1, doubled: {$multiply: ["$total", 2]}}`, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run.Fields, []string{"_id", "testItem"}) {
		t.Errorf("collection fields = %v", run.Fields)
	}
	if len(run.Stages[0].Docs) != 3 || !run.Stages[1].Skipped || len(run.Stages[2].Docs) != 1 {
		t.Fatalf("stages = %+v", run.Stages)
	}
	if !reflect.DeepEqual(run.Stages[2].Fields, []string{"_id", "n", "total"}) || !reflect.DeepEqual(run.Stages[3].Fields, []string{"doubled", "total"}) {
		t.Errorf("fields = %v / %v", run.Stages[2].Fields, run.Stages[3].Fields)
	}
	if got := run.Stages[3].Docs[0].Lookup("doubled").AsInt64(); got != 18 { // (2+3+4) * 2
		t.Errorf("doubled = %d, want 18", got)
	}

	// A server-side error stays on its stage; writes and server code are refused before the server sees them.
	run, err = pool.PreviewPipeline(ctx, "t", testDB, "items", []service.PipelineStage{
		{Op: "$group", Body: `{_id: 1, x: {$nope: 1}}`, Enabled: true},
		{Op: "$limit", Body: `1`, Enabled: true},
	})
	if err != nil || run.Stages[0].Err == "" || !run.Stages[1].Skipped {
		t.Errorf("server error: %+v, %v", run, err)
	}
	run, _ = pool.PreviewPipeline(ctx, "t", testDB, "items", []service.PipelineStage{{Op: "$match", Body: `{$where: "true"}`, Enabled: true}})
	if !strings.Contains(run.Stages[0].Err, "not allowed") {
		t.Errorf("$where: %+v", run.Stages[0])
	}
	if _, err := pool.PreviewPipeline(ctx, "t", testDB, "nope", nil); !errors.Is(err, service.ErrCollectionNotFound) {
		t.Errorf("unknown collection: %v", err)
	}
}
