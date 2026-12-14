package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/query"
)

const (
	// MaxPipelineStages bounds the designer's stage list.
	MaxPipelineStages = 20
	// PipelinePreviewDocs is how many documents each stage previews.
	PipelinePreviewDocs = 20
	// pipelineSampleDocs are sampled to learn the collection's field names.
	pipelineSampleDocs = 50
	// maxFieldDepth and maxFields bound the field names offered for completion.
	maxFieldDepth = 4
	maxFields     = 400
	// pipelineTimeout limits the whole preview run.
	pipelineTimeout = 30 * time.Second
)

// PipelineOperators lists the stages the designer offers. Stages that write
// ($out, $merge) are left out on purpose.
var PipelineOperators = []string{
	"$match", "$group", "$project", "$sort", "$limit", "$skip", "$unwind", "$lookup", "$addFields", "$set",
	"$unset", "$count", "$sample", "$facet", "$bucket", "$bucketAuto", "$replaceRoot", "$replaceWith",
	"$sortByCount", "$graphLookup", "$redact", "$unionWith",
}

// forbiddenOperators run code on the server or write; the designer refuses them
// wherever they appear in a stage.
var forbiddenOperators = []string{"$out", "$merge", "$function", "$accumulator", "$where"}

// PipelineStage is one stage as the user typed it.
type PipelineStage struct {
	// Op is the stage operator such as $match; Body is the mongo-shell text
	// of its value, for example {status: "A"}.
	Op, Body string
	Enabled  bool
}

// StageResult is the outcome of one stage's preview.
type StageResult struct {
	// Docs are the first documents the pipeline up to this stage produces.
	Docs []bson.Raw
	// Fields are the field names in Docs, for completion in the next stage.
	Fields []string
	// Err explains why the stage could not run; Skipped marks disabled stages
	// and stages after a failure.
	Err     string
	Skipped bool
}

// PipelineRun is the result of previewing a pipeline.
type PipelineRun struct {
	// Fields are the field names of the collection itself, from a sample.
	Fields []string
	Stages []StageResult
}

type aggregator interface {
	Aggregate(ctx context.Context, database, collection string, pipeline bson.A) ([]bson.Raw, error)
}

// parseStage turns one stage into its document.
func parseStage(stage PipelineStage) (bson.D, error) {
	if !slices.Contains(PipelineOperators, stage.Op) {
		return nil, badQuery("%q is not a supported stage", stage.Op)
	}
	if strings.TrimSpace(stage.Body) == "" {
		return nil, badQuery("%s needs a value, for example {}", stage.Op)
	}
	value, err := query.ParseShell(stage.Body)
	if err != nil {
		return nil, badQuery("%v", err)
	}
	if name := forbiddenIn(value); name != "" {
		return nil, badQuery("%s is not allowed in the designer", name)
	}
	return bson.D{{Key: stage.Op, Value: value}}, nil
}

// forbiddenIn returns the first forbidden operator found in a parsed value.
func forbiddenIn(value any) string {
	switch v := value.(type) {
	case bson.D:
		for _, element := range v {
			if slices.Contains(forbiddenOperators, element.Key) {
				return element.Key
			}
			if found := forbiddenIn(element.Value); found != "" {
				return found
			}
		}
	case bson.A:
		for _, item := range v {
			if found := forbiddenIn(item); found != "" {
				return found
			}
		}
	}
	return ""
}

// PipelineText renders the enabled stages as one mongo-shell array, the form
// the collection view's Aggregate box takes.
func PipelineText(stages []PipelineStage) string {
	var parts []string
	for _, stage := range stages {
		if stage.Enabled && strings.TrimSpace(stage.Body) != "" {
			parts = append(parts, "  {"+stage.Op+": "+strings.TrimSpace(stage.Body)+"}")
		}
	}
	if len(parts) == 0 {
		return "[]"
	}
	return "[\n" + strings.Join(parts, ",\n") + "\n]"
}

// FieldNames lists the dotted field paths found in documents, sorted. Arrays
// contribute the paths of their embedded documents.
func FieldNames(documents []bson.Raw) []string {
	seen := map[string]bool{}
	var walk func(prefix string, raw bson.Raw, depth int)
	walk = func(prefix string, raw bson.Raw, depth int) {
		elements, err := raw.Elements()
		if err != nil {
			return
		}
		for _, element := range elements {
			if len(seen) >= maxFields {
				return
			}
			path := prefix + element.Key()
			seen[path] = true
			if depth >= maxFieldDepth {
				continue
			}
			value := element.Value()
			switch value.Type {
			case bson.TypeEmbeddedDocument:
				walk(path+".", value.Document(), depth+1)
			case bson.TypeArray:
				items, err := bson.Raw(value.Array()).Values()
				if err != nil {
					continue
				}
				for _, item := range items {
					if item.Type == bson.TypeEmbeddedDocument {
						walk(path+".", item.Document(), depth+1)
					}
				}
			}
		}
	}
	for _, document := range documents {
		walk("", document, 1)
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// previewPipeline runs the stages one prefix at a time. A stage that fails
// stops the run; stages behind it are marked skipped.
func previewPipeline(ctx context.Context, client aggregator, database, collection string, stages []PipelineStage) (PipelineRun, error) {
	if len(stages) > MaxPipelineStages {
		return PipelineRun{}, badQuery("at most %d stages", MaxPipelineStages)
	}
	ctx, cancel := context.WithTimeout(ctx, pipelineTimeout)
	defer cancel()

	var run PipelineRun
	sample, err := client.Aggregate(ctx, database, collection, bson.A{bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: pipelineSampleDocs}}}}})
	if err != nil {
		return PipelineRun{}, err
	}
	run.Fields = FieldNames(sample)

	run.Stages = make([]StageResult, len(stages))
	var prefix bson.A
	failed := false
	for index, stage := range stages {
		result := &run.Stages[index]
		if failed || !stage.Enabled {
			result.Skipped = true
			continue
		}
		document, err := parseStage(stage)
		if err != nil {
			result.Err, failed = strings.TrimPrefix(err.Error(), ErrBadQuery.Error()+": "), true
			continue
		}
		prefix = append(prefix, document)
		limited := append(slices.Clone(prefix), bson.D{{Key: "$limit", Value: PipelinePreviewDocs}})
		documents, err := client.Aggregate(ctx, database, collection, limited)
		switch {
		case err == nil:
			result.Docs, result.Fields = documents, FieldNames(documents)
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			result.Err, failed = "the preview took too long; narrow it with an earlier $match or $limit", true
		default:
			result.Err, failed = serverMessage(err), true
		}
	}
	return run, nil
}

// serverMessage keeps the part of a driver error that explains the problem.
func serverMessage(err error) string {
	text := err.Error()
	if _, after, found := strings.Cut(text, ": "); found && strings.HasPrefix(text, "aggregate on") {
		return after
	}
	return text
}

// PreviewPipeline runs the designer's stages against a collection and returns
// each stage's first documents. Disabled stages are left out of the pipeline.
func (p *Pool) PreviewPipeline(ctx context.Context, name, database, collection string, stages []PipelineStage) (PipelineRun, error) {
	client, err := p.documentClient(ctx, name, database, collection)
	if err != nil {
		return PipelineRun{}, err
	}
	run, err := previewPipeline(ctx, client, database, collection, stages)
	if err != nil && !errors.Is(err, ErrBadQuery) {
		return PipelineRun{}, fmt.Errorf("preview pipeline: %w", err)
	}
	return run, err
}
