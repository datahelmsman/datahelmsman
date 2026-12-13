package mongo

import (
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func explainFixture(t *testing.T, winningPlan any) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(bson.D{
		{Key: "queryPlanner", Value: bson.D{
			{Key: "winningPlan", Value: winningPlan},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWinningPlanSummary(t *testing.T) {
	t.Parallel()

	collscan := explainFixture(t, bson.D{
		{Key: "stage", Value: "COLLSCAN"},
	})
	summary, err := winningPlanSummary(collscan)
	if err != nil {
		t.Fatal(err)
	}
	if summary != "COLLSCAN" {
		t.Fatalf("summary = %q, want COLLSCAN", summary)
	}

	// An index scan wrapped in a fetch, with the index name attached.
	indexed := explainFixture(t, bson.D{
		{Key: "stage", Value: "FETCH"},
		{Key: "inputStage", Value: bson.D{
			{Key: "stage", Value: "IXSCAN"},
			{Key: "indexName", Value: "kind_1"},
		}},
	})
	summary, err = winningPlanSummary(indexed)
	if err != nil {
		t.Fatal(err)
	}
	if summary != "FETCH → IXSCAN (kind_1)" {
		t.Fatalf("summary = %q", summary)
	}

	// OR plans fan out over inputStages.
	orchestrated := explainFixture(t, bson.D{
		{Key: "stage", Value: "SUBPLAN"},
		{Key: "inputStages", Value: bson.A{
			bson.D{{Key: "stage", Value: "COLLSCAN"}},
			bson.D{{Key: "stage", Value: "COLLSCAN"}},
		}},
	})
	summary, err = winningPlanSummary(orchestrated)
	if err != nil {
		t.Fatal(err)
	}
	if summary != "SUBPLAN → COLLSCAN → COLLSCAN" {
		t.Fatalf("summary = %q", summary)
	}

	// A malformed explain result is an error, not a panic.
	broken, err := bson.Marshal(bson.D{{Key: "queryPlanner", Value: bson.D{}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := winningPlanSummary(broken); err == nil {
		t.Fatal("missing winning plan did not fail")
	}
}
