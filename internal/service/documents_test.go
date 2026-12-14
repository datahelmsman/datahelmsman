package service

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/query"
)

func TestSimpleValueAutoDetectsTypedValues(t *testing.T) {
	t.Parallel()
	id, _ := bson.ObjectIDFromHex("0123456789abcdef01234567")
	uuid, _ := query.ParseUUID("12345678-1234-1234-1234-123456789abc")
	tests := []struct {
		name, kind, value string
		want              any
	}{
		{"objectid", "S", "0123456789abcdef01234567", bson.D{{Key: "$in", Value: bson.A{"0123456789abcdef01234567", id}}}},
		{"default type is S", "", "0123456789abcdef01234567", bson.D{{Key: "$in", Value: bson.A{"0123456789abcdef01234567", id}}}},
		{"uuid", "S", "12345678-1234-1234-1234-123456789abc", bson.D{{Key: "$in", Value: bson.A{"12345678-1234-1234-1234-123456789abc", uuid}}}},
		{"true", "S", "True", bson.D{{Key: "$in", Value: bson.A{"True", true}}}},
		{"false", "s", "false", bson.D{{Key: "$in", Value: bson.A{"false", false}}}},
		{"plain string", "S", "bool-string", "bool-string"},
		{"number", "N", "5", int32(5)},
		{"float", "N", "1.5", 1.5},
		{"oid", "O", "0123456789abcdef01234567", id},
		{"regex", "R", "^a", bson.Regex{Pattern: "^a", Options: "i"}},
		{"uuid type", "U", "12345678-1234-1234-1234-123456789abc", uuid},
		{"json", "J", `{a:1}`, bson.D{{Key: "a", Value: int32(1)}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := simpleValue(test.kind, test.value)
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("simpleValue(%q, %q) = %#v, %v; want %#v", test.kind, test.value, got, err, test.want)
			}
		})
	}
	for _, bad := range [][2]string{{"N", "abc"}, {"N", "NaN"}, {"O", "xyz"}, {"U", "xyz"}, {"J", "{"}, {"Z", "x"}} {
		if _, err := simpleValue(bad[0], bad[1]); !errors.Is(err, ErrBadQuery) {
			t.Errorf("simpleValue(%q, %q) error = %v, want ErrBadQuery", bad[0], bad[1], err)
		}
	}
}

func TestFilterOrPipeline(t *testing.T) {
	t.Parallel()
	one := bson.D{{Key: "testItem", Value: int32(1)}}

	filter, pipeline, err := filterOrPipeline(DocumentsRequest{Query: "{testItem:1}"})
	if err != nil || pipeline != nil || !reflect.DeepEqual(filter, one) {
		t.Fatalf("document query = %v %v %v", filter, pipeline, err)
	}
	filter, pipeline, err = filterOrPipeline(DocumentsRequest{})
	if err != nil || pipeline != nil || len(filter) != 0 {
		t.Fatalf("empty query = %v %v %v", filter, pipeline, err)
	}
	// Simple search wins over the query box, like mongo-express.
	filter, _, err = filterOrPipeline(DocumentsRequest{Key: "k", Value: "v", Query: "{a:1}"})
	if err != nil || !reflect.DeepEqual(filter, bson.D{{Key: "k", Value: "v"}}) {
		t.Fatalf("simple search = %v %v", filter, err)
	}
	// Aggregate: empty text and [] fall back to find-all.
	for _, text := range []string{"", "[]"} {
		filter, pipeline, err = filterOrPipeline(DocumentsRequest{Aggregate: true, Query: text})
		if err != nil || pipeline != nil || len(filter) != 0 {
			t.Fatalf("aggregate %q = %v %v %v", text, filter, pipeline, err)
		}
	}
	_, pipeline, err = filterOrPipeline(DocumentsRequest{Aggregate: true, Query: "[{$match:{testItem:1}}]"})
	if err != nil || len(pipeline) != 1 {
		t.Fatalf("pipeline = %v %v", pipeline, err)
	}
	for _, request := range []DocumentsRequest{
		{Query: "[]"},                      // array without Aggregate
		{Query: "{a:"},                     // syntax error
		{Query: "5"},                       // scalar
		{Aggregate: true, Query: "[1]"},    // stage not a document
		{Query: "{a: require('fs')}"},      // code is never evaluated
		{Key: "k", Value: "v", Type: "ZZ"}, // unknown type
	} {
		if _, _, err := filterOrPipeline(request); !errors.Is(err, ErrBadQuery) {
			t.Errorf("filterOrPipeline(%+v) error = %v, want ErrBadQuery", request, err)
		}
	}
}

func TestAggregatePages(t *testing.T) {
	t.Parallel()
	pipeline := bson.A{bson.D{{Key: "$match", Value: bson.D{}}}}
	got := aggregatePages(pipeline, bson.D{{Key: "a", Value: int32(-1)}}, bson.D{{Key: "a", Value: int32(1)}}, 20, 10)
	if len(got) != 3 {
		t.Fatalf("stages = %d, want match, sort, facet: %v", len(got), got)
	}
	facet := got[2].(bson.D)[0].Value.(bson.D)[1].Value.(bson.A)
	if len(facet) != 3 || facet[0].(bson.D)[0].Value != int64(20) || facet[1].(bson.D)[0].Value != int64(10) {
		t.Fatalf("facet items = %v", facet)
	}
	if len(pipeline) != 1 {
		t.Fatal("aggregatePages modified its input")
	}
}

type fakeLister struct {
	databases   []string
	collections []string
}

func (f fakeLister) ListDatabases(context.Context) ([]string, error) { return f.databases, nil }

func (f fakeLister) ListCollections(context.Context, string) ([]string, error) {
	return f.collections, nil
}

func TestMissingDatabaseAndCollection(t *testing.T) {
	t.Parallel()
	client := fakeLister{databases: []string{"db"}, collections: []string{"b", "a"}}
	if _, err := collectionsOf(context.Background(), client, "nope"); !errors.Is(err, ErrDatabaseNotFound) {
		t.Fatalf("missing database error = %v", err)
	}
	if err := requireCollection(context.Background(), client, "db", "nope"); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("missing collection error = %v", err)
	}
	if err := requireCollection(context.Background(), client, "db", "a"); err != nil {
		t.Fatalf("existing collection error = %v", err)
	}
	names, _ := collectionsOf(context.Background(), client, "db")
	if !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Fatalf("names = %v, want sorted", names)
	}
}

func TestResolveSort(t *testing.T) {
	header := bson.D{{Key: "a", Value: int32(1)}}
	got, err := resolveSort(DocumentsRequest{Sort: header})
	if err != nil || len(got) != 1 || got[0].Key != "a" {
		t.Fatalf("header sort = %v, %v", got, err)
	}
	got, err = resolveSort(DocumentsRequest{Sort: header, Order: "{age: -1, name: 1}"})
	if err != nil || len(got) != 2 || got[0].Key != "age" || got[1].Key != "name" {
		t.Fatalf("typed order = %v, %v", got, err)
	}
	for _, bad := range []string{"{age: 2}", "{age: 'x'}", "[1]", "{age: {$x: 1}}", "{"} {
		if _, err := resolveSort(DocumentsRequest{Order: bad}); !errors.Is(err, ErrBadQuery) {
			t.Errorf("order %q: err = %v, want ErrBadQuery", bad, err)
		}
	}
	if _, err := resolveSort(DocumentsRequest{Order: "{score: {$meta: 'textScore'}}"}); err != nil {
		t.Errorf("$meta rejected: %v", err)
	}
}

func TestQueryJSON(t *testing.T) {
	pool := &Pool{pageSize: 25}
	got, err := pool.QueryJSON(DocumentsRequest{Query: "{age: {$gt: 5}, _id: ObjectId('507f1f77bcf86cd799439011')}", Projection: "{name: 1}", Order: "{age: -1}"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Limit != 25 || got.Pipeline != "" {
		t.Errorf("limit/pipeline = %d %q", got.Limit, got.Pipeline)
	}
	for field, want := range map[string]string{
		got.Filter:     `{"age":{"$gt":5},"_id":{"$oid":"507f1f77bcf86cd799439011"}}`,
		got.Projection: `{"name":1}`,
		got.Sort:       `{"age":-1}`,
	} {
		if field != want {
			t.Errorf("got %s, want %s", field, want)
		}
	}
	aggregate, err := pool.QueryJSON(DocumentsRequest{Query: "[{$match: {a: 1}}]", Aggregate: true, Order: "{a: 1}"})
	if err != nil || aggregate.Pipeline != `[{"$match":{"a":1}}, {"$sort":{"a":1}}]` || aggregate.Filter != "" {
		t.Errorf("aggregate = %+v, %v", aggregate, err)
	}
	if _, err := pool.QueryJSON(DocumentsRequest{Query: "{"}); !errors.Is(err, ErrBadQuery) {
		t.Errorf("bad query: %v", err)
	}
}
