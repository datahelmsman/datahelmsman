package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

func pipelineBackend(writes *[]string) fakeBackend {
	backend := fakeBackend{connections: []config.Connection{{ID: "dev", Name: "dev", URI: "mongodb://h"}}, writes: writes}
	backend.pipeline = func(stages []service.PipelineStage) (service.PipelineRun, error) {
		doc, _ := bson.Marshal(bson.D{{Key: "name", Value: "Ada"}, {Key: "age", Value: 36}})
		run := service.PipelineRun{Fields: []string{"age", "name"}, Stages: make([]service.StageResult, len(stages))}
		for index := range stages {
			run.Stages[index] = service.StageResult{Docs: []bson.Raw{doc}, Fields: []string{"name", "total"}}
		}
		return run, nil
	}
	return backend
}

func TestPipelineDesignerPageShowsStagesPreviewsAndCompletionData(t *testing.T) {
	var writes []string
	c := newClient(t, pipelineBackend(&writes), web.Options{ReadOnly: true}) // previews only read
	response, body := c.get("/c/dev/db/app/people/pipeline")
	expectStatus(t, response, 200)
	for _, want := range []string{"Aggregation pipeline: people", `name="op.0"`, `name="body.0"`, "Output: 1 document in the preview", "Ada", "+ Stage", "pipeline.js", `data-fields="[&quot;age&quot;,&quot;name&quot;]"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if len(writes) != 1 {
		t.Errorf("requests = %v", writes)
	}
}

func TestPipelineFormActionsAddMoveAndRemoveStages(t *testing.T) {
	var writes []string
	c := newClient(t, pipelineBackend(&writes), web.Options{})
	headers := hxHeaders(t, c)
	post := func(form url.Values) string {
		t.Helper()
		writes = nil
		response, body := c.do(http.MethodPost, "/c/dev/db/app/people/pipeline", headers, form)
		expectStatus(t, response, 200)
		if strings.Contains(body, "<html") {
			t.Error("htmx request got a full page")
		}
		if len(writes) != 1 {
			t.Fatalf("requests = %v", writes)
		}
		return writes[0]
	}
	base := url.Values{"n": {"2"}, "op.0": {"$match"}, "body.0": {"{a: 1}"}, "on.0": {"on"}, "op.1": {"$limit"}, "body.1": {"5"}, "on.1": {"on"}}
	with := func(act string) url.Values {
		form := url.Values{}
		for key, list := range base {
			form[key] = list
		}
		form.Set("act", act)
		return form
	}
	if got := post(with("run")); !strings.Contains(got, "Op:$match Body:{a: 1} Enabled:true") || !strings.Contains(got, "Op:$limit") {
		t.Errorf("run: %s", got)
	}
	if got := post(with("add")); strings.Count(got, "Op:") != 3 {
		t.Errorf("add: %s", got)
	}
	if got := post(with("del.0")); strings.Count(got, "Op:") != 1 || !strings.Contains(got, "Op:$limit") {
		t.Errorf("del: %s", got)
	}
	if got := post(with("up.1")); strings.Index(got, "$limit") > strings.Index(got, "$match") {
		t.Errorf("up: %s", got)
	}
	if got := post(with("down.0")); strings.Index(got, "$limit") > strings.Index(got, "$match") {
		t.Errorf("down: %s", got)
	}
	// Nonsense positions change nothing; deleting the last stage leaves a fresh one.
	if got := post(with("del.9")); strings.Count(got, "Op:") != 2 {
		t.Errorf("del.9: %s", got)
	}
	if got := post(url.Values{"n": {"1"}, "op.0": {"$match"}, "act": {"del.0"}}); strings.Count(got, "Op:") != 1 {
		t.Errorf("empty list: %s", got)
	}
	// A disabled stage stays in the form but is passed on disabled.
	off := with("run")
	off.Del("on.1")
	if got := post(off); !strings.Contains(got, "Op:$limit Body:5 Enabled:false") {
		t.Errorf("disabled: %s", got)
	}
}

func TestPipelineShowsStageErrorsAndLinksToCollectionAndCode(t *testing.T) {
	backend := pipelineBackend(nil)
	backend.pipeline = func(stages []service.PipelineStage) (service.PipelineRun, error) {
		return service.PipelineRun{Stages: []service.StageResult{{Err: "unknown group operator '$bogus'"}, {Skipped: true}}}, nil
	}
	c := newClient(t, backend, web.Options{})
	_, body := c.do(http.MethodPost, "/c/dev/db/app/people/pipeline", hxHeaders(t, c), url.Values{
		"n": {"2"}, "op.0": {"$group"}, "body.0": {"{x}"}, "on.0": {"on"}, "op.1": {"$limit"}, "body.1": {"1"}, "on.1": {"on"},
	})
	for _, want := range []string{`role="alert"`, "unknown group operator", "Not run because an earlier stage failed", "Open in the collection view", "runAggregate=on", "/c/dev/db/app/people/snippet?"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
}

func TestCollectionPageLinksToThePipelineDesigner(t *testing.T) {
	c := newClient(t, fakeBackend{connections: []config.Connection{{ID: "dev", Name: "dev", URI: "mongodb://h"}}}, web.Options{})
	_, body := c.get("/c/dev/db/app/people")
	if !strings.Contains(body, `href="/c/dev/db/app/people/pipeline"`) {
		t.Errorf("no designer link:\n%s", body)
	}
}
