package service

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type fakeAggregator struct {
	calls []bson.A
	fail  func(pipeline bson.A) error
}

func raw(t *testing.T, document bson.D) bson.Raw {
	t.Helper()
	data, err := bson.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (f *fakeAggregator) Aggregate(_ context.Context, _, _ string, pipeline bson.A) ([]bson.Raw, error) {
	f.calls = append(f.calls, pipeline)
	if f.fail != nil {
		if err := f.fail(pipeline); err != nil {
			return nil, err
		}
	}
	data, _ := bson.Marshal(bson.D{{Key: "name", Value: "x"}, {Key: "address", Value: bson.D{{Key: "city", Value: "Wien"}}}, {Key: "tags", Value: bson.A{bson.D{{Key: "k", Value: 1}}}}})
	return []bson.Raw{data}, nil
}

func TestFieldNamesFlattenNestedDocumentsAndArrays(t *testing.T) {
	documents := []bson.Raw{
		raw(t, bson.D{{Key: "a", Value: 1}, {Key: "b", Value: bson.D{{Key: "c", Value: 2}}}, {Key: "items", Value: bson.A{bson.D{{Key: "sku", Value: "s"}}, 5}}}),
		raw(t, bson.D{{Key: "z", Value: true}}),
	}
	want := []string{"a", "b", "b.c", "items", "items.sku", "z"}
	if got := FieldNames(documents); !reflect.DeepEqual(got, want) {
		t.Errorf("FieldNames = %v, want %v", got, want)
	}
}

func TestParseStageRefusesWritesAndServerCode(t *testing.T) {
	for _, bad := range []PipelineStage{
		{Op: "$out", Body: `"x"`}, {Op: "$merge", Body: `{into: "x"}`},
		{Op: "$match", Body: `{$where: "1"}`},
		{Op: "$addFields", Body: `{x: {$function: {body: "f", args: [], lang: "js"}}}`},
		{Op: "$group", Body: `{_id: null, v: {$accumulator: {}}}`},
		{Op: "$match", Body: ``}, {Op: "$match", Body: `{`}, {Op: "nope", Body: `{}`},
	} {
		if _, err := parseStage(bad); !errors.Is(err, ErrBadQuery) {
			t.Errorf("%+v accepted: %v", bad, err)
		}
	}
	got, err := parseStage(PipelineStage{Op: "$limit", Body: "5"})
	if err != nil || len(got) != 1 || got[0].Key != "$limit" || got[0].Value != int32(5) {
		t.Errorf("limit stage = %v, %v", got, err)
	}
	if _, err := parseStage(PipelineStage{Op: "$count", Body: `"n"`}); err != nil {
		t.Errorf("count: %v", err)
	}
}

func TestPreviewRunsEachPrefixAndStopsAtFailures(t *testing.T) {
	client := &fakeAggregator{}
	stages := []PipelineStage{
		{Op: "$match", Body: `{a: 1}`, Enabled: true},
		{Op: "$sort", Body: `{a: 1}`, Enabled: false},
		{Op: "$limit", Body: `3`, Enabled: true},
	}
	run, err := previewPipeline(context.Background(), client, "db", "c", stages)
	if err != nil {
		t.Fatal(err)
	}
	// One $sample for the collection fields, then a prefix run per enabled stage.
	if len(client.calls) != 3 {
		t.Fatalf("calls = %d: %v", len(client.calls), client.calls)
	}
	if len(client.calls[1]) != 2 || len(client.calls[2]) != 3 { // prefix + the preview $limit
		t.Errorf("prefixes: %v", client.calls)
	}
	if !run.Stages[1].Skipped || run.Stages[0].Err != "" || len(run.Stages[2].Docs) != 1 || !reflect.DeepEqual(run.Stages[2].Fields, []string{"address", "address.city", "name", "tags", "tags.k"}) {
		t.Errorf("run = %+v", run)
	}
	if len(run.Fields) == 0 {
		t.Error("no collection fields")
	}

	// A parse error stops the run: later stages are skipped.
	client = &fakeAggregator{}
	run, _ = previewPipeline(context.Background(), client, "db", "c", []PipelineStage{
		{Op: "$match", Body: `{`, Enabled: true}, {Op: "$limit", Body: `1`, Enabled: true},
	})
	if run.Stages[0].Err == "" || !run.Stages[1].Skipped || len(client.calls) != 1 {
		t.Errorf("after parse error: %+v, calls %d", run, len(client.calls))
	}
	// A server error is reported on its stage.
	client = &fakeAggregator{fail: func(p bson.A) error {
		if len(p) == 2 {
			return errors.New("aggregate on \"db\".\"c\": unknown group operator '$bogus'")
		}
		return nil
	}}
	run, _ = previewPipeline(context.Background(), client, "db", "c", []PipelineStage{
		{Op: "$group", Body: `{_id: 1, x: {$bogus: 1}}`, Enabled: true},
	})
	if run.Stages[0].Err != "unknown group operator '$bogus'" {
		t.Errorf("server error = %q", run.Stages[0].Err)
	}
	if _, err := previewPipeline(context.Background(), &fakeAggregator{}, "db", "c", make([]PipelineStage, MaxPipelineStages+1)); !errors.Is(err, ErrBadQuery) {
		t.Errorf("too many stages: %v", err)
	}
}

func TestPipelineText(t *testing.T) {
	got := PipelineText([]PipelineStage{
		{Op: "$match", Body: " {a: 1} ", Enabled: true}, {Op: "$sort", Body: "{a: 1}"}, {Op: "$limit", Body: "5", Enabled: true},
	})
	if want := "[\n  {$match: {a: 1}},\n  {$limit: 5}\n]"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if PipelineText(nil) != "[]" {
		t.Error("empty pipeline")
	}
	// The text the designer shares parses as an Aggregate query.
	if _, pipeline, err := filterOrPipeline(DocumentsRequest{Query: got, Aggregate: true}); err != nil || len(pipeline) != 2 {
		t.Errorf("round trip: %v %v", pipeline, err)
	}
}
