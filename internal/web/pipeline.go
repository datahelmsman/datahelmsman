package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// completionOperators are the names offered while typing a stage body: query
// operators, accumulators and the common expression operators.
var completionOperators = []string{
	"$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$in", "$nin", "$and", "$or", "$nor", "$not", "$exists", "$type", "$regex",
	"$expr", "$elemMatch", "$size", "$all", "$mod", "$text",
	"$sum", "$avg", "$min", "$max", "$first", "$last", "$push", "$addToSet", "$count", "$stdDevPop", "$stdDevSamp",
	"$add", "$subtract", "$multiply", "$divide", "$mod", "$pow", "$sqrt", "$abs", "$ceil", "$floor", "$round", "$trunc",
	"$concat", "$substr", "$substrCP", "$toUpper", "$toLower", "$trim", "$split", "$strLenCP", "$indexOfCP",
	"$cond", "$ifNull", "$switch", "$literal", "$let", "$map", "$filter", "$reduce", "$arrayElemAt", "$concatArrays",
	"$slice", "$isArray", "$arrayToObject", "$objectToArray", "$mergeObjects", "$setUnion", "$in",
	"$dateToString", "$dateFromString", "$year", "$month", "$dayOfMonth", "$dayOfWeek", "$hour", "$minute", "$dateAdd", "$dateDiff",
	"$toString", "$toInt", "$toDouble", "$toDate", "$toObjectId", "$convert", "$type",
	"$meta", "$$ROOT", "$$CURRENT", "$$REMOVE", "$$NOW",
}

func (s *Server) pipelineURL(conn, database, collection string) string {
	return s.collURL(conn, database, collection) + "/pipeline"
}

// stagesFromForm reads the designer's form and applies the pressed button.
func stagesFromForm(form url.Values) []service.PipelineStage {
	count, _ := strconv.Atoi(form.Get("n"))
	count = min(max(count, 0), service.MaxPipelineStages)
	stages := make([]service.PipelineStage, 0, count)
	for index := 0; index < count; index++ {
		number := strconv.Itoa(index)
		stages = append(stages, service.PipelineStage{
			Op: form.Get("op." + number), Body: form.Get("body." + number), Enabled: form.Get("on."+number) == "on",
		})
	}
	action := form.Get("act")
	kind, position, hasPosition := strings.Cut(action, ".")
	index, err := strconv.Atoi(position)
	valid := hasPosition && err == nil && index >= 0 && index < len(stages)
	switch {
	case action == "add" && len(stages) < service.MaxPipelineStages:
		stages = append(stages, service.PipelineStage{Op: "$match", Body: "{}", Enabled: true})
	case kind == "del" && valid:
		stages = append(stages[:index], stages[index+1:]...)
	case kind == "up" && valid && index > 0:
		stages[index-1], stages[index] = stages[index], stages[index-1]
	case kind == "down" && valid && index < len(stages)-1:
		stages[index], stages[index+1] = stages[index+1], stages[index]
	}
	if len(stages) == 0 {
		stages = append(stages, service.PipelineStage{Op: "$match", Body: "{}", Enabled: true})
	}
	return stages
}

// pipeline serves the designer: GET opens it with one empty $match, POST
// carries the stage list and answers with the refreshed designer.
func (s *Server) pipeline(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	var stages []service.PipelineStage
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		stages = stagesFromForm(r.PostForm)
	} else {
		stages = []service.PipelineStage{{Op: "$match", Body: "{}", Enabled: true}}
	}

	view := ui.PipelineView{
		Action: s.pipelineURL(conn, database, collection), Operators: service.PipelineOperators,
		Completions: completionOperators, MaxStages: service.MaxPipelineStages,
	}
	run, err := s.backend.PreviewPipeline(r.Context(), conn, database, collection, stages)
	status := http.StatusOK
	switch {
	case errors.Is(err, service.ErrBadQuery):
		status, view.Error = http.StatusBadRequest, err.Error()
	case err != nil:
		s.fail(w, r, err, conn, database)
		return
	}

	fields := run.Fields
	for index, stage := range stages {
		item := ui.PipelineStageView{Op: stage.Op, Body: stage.Body, Enabled: stage.Enabled, Fields: fields, First: index == 0, Last: index == len(stages)-1}
		if index < len(run.Stages) {
			result := run.Stages[index]
			item.Err, item.Skipped = result.Err, result.Skipped
			for position, document := range result.Docs {
				item.Docs = append(item.Docs, ui.DocCard{ID: "stage-" + strconv.Itoa(index) + "-" + strconv.Itoa(position), Body: ui.DocumentBody(document, s.opts.MaxPropSize)})
			}
			if result.Err == "" && !result.Skipped {
				fields = result.Fields
			}
		}
		view.Stages = append(view.Stages, item)
	}
	if text := service.PipelineText(stages); text != "[]" {
		view.Text = text
		query := url.Values{"query": {text}, "runAggregate": {"on"}}.Encode()
		view.CollectionURL = s.collURL(conn, database, collection) + "?" + query
		view.CodeURL = s.collURL(conn, database, collection) + "/snippet?" + query
	}

	designer := ui.PipelineDesigner(view)
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Boosted") == "" {
		render(w, status, ui.InjectCSRF(designer, s.sessions.get(w, r).CSRF).Render())
		return
	}
	script := s.url("static/complete.js")
	s.page(w, r, status, "Pipeline · "+collection, ui.PipelinePage(s.crumbs(conn, database, collection), collection, designer, script))
}
