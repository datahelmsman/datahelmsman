package query

import (
	"math"
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestDefault(t *testing.T) {
	t.Parallel()

	got := Default()
	if !reflect.DeepEqual(got.Filter(), bson.D{}) {
		t.Fatalf("Filter() = %#v, want empty document", got.Filter())
	}
	if !reflect.DeepEqual(got.Projection(), bson.D{}) {
		t.Fatalf("Projection() = %#v, want empty document", got.Projection())
	}
	wantSort := bson.D{{Key: "_id", Value: int32(1)}}
	if !reflect.DeepEqual(got.Sort(), wantSort) {
		t.Fatalf("Sort() = %#v, want %#v", got.Sort(), wantSort)
	}
	if got.Limit() != DefaultLimit {
		t.Fatalf("Limit() = %d, want %d", got.Limit(), DefaultLimit)
	}
}

func TestQueryCopiesDocumentsAndEquality(t *testing.T) {
	t.Parallel()

	source := bson.D{{Key: "nested", Value: bson.D{{Key: "items", Value: bson.A{"first"}}}}}
	got, err := New(source, bson.D{}, bson.D{{Key: "name", Value: int32(-1)}}, 17)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	clone := got.Clone()
	if !got.Equal(clone) || !clone.Equal(got) {
		t.Fatal("Clone() is not equal to source query")
	}

	// Mutating constructor input must not alter the query.
	source[0].Value.(bson.D)[0].Value.(bson.A)[0] = "changed source"
	if got.Filter()[0].Value.(bson.D)[0].Value.(bson.A)[0] != "first" {
		t.Fatal("query aliases constructor input")
	}

	// Mutating an accessor result must not alter the query or its clone.
	returned := got.Filter()
	returned[0].Value.(bson.D)[0].Value.(bson.A)[0] = "changed result"
	if got.Filter()[0].Value.(bson.D)[0].Value.(bson.A)[0] != "first" {
		t.Fatal("query aliases accessor result")
	}
	if !got.Equal(clone) {
		t.Fatal("mutating accessor result changed equality")
	}

	different, err := New(got.Filter(), got.Projection(), got.Sort(), 18)
	if err != nil {
		t.Fatalf("New(different) error = %v", err)
	}
	if got.Equal(different) {
		t.Fatal("queries with different limits compare equal")
	}
}

func TestQueryEqualityHandlesNaN(t *testing.T) {
	t.Parallel()

	query, err := New(bson.D{{Key: "value", Value: math.NaN()}}, bson.D{}, bson.D{}, 1)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if !query.Equal(query.Clone()) {
		t.Fatal("query containing NaN is not equal to its clone")
	}
}

func TestNewRejectsInvalidLimit(t *testing.T) {
	t.Parallel()

	for _, limit := range []int64{-1, 0, MaxLimit + 1} {
		if _, err := New(bson.D{}, bson.D{}, bson.D{}, limit); err == nil {
			t.Errorf("New(..., %d) unexpectedly succeeded", limit)
		}
	}
}
