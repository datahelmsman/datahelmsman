package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/chasefleming/elem-go/attrs"

	"github.com/chasefleming/elem-go"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/bsonfmt"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) connURL(conn string) string {
	return s.url("c/" + url.PathEscape(conn) + "/")
}

func (s *Server) dbURL(conn, database string) string {
	return s.url("c/" + url.PathEscape(conn) + "/db/" + url.PathEscape(database))
}

func (s *Server) collURL(conn, database, collection string) string {
	return s.dbURL(conn, database) + "/" + url.PathEscape(collection)
}

func (s *Server) crumbs(conn, database, collection string) elem.Node {
	links := []ui.Link{{Label: "Connections", URL: s.url("/"), Page: true}}
	if conn != "" {
		label := s.backend.ConnectionName(conn)
		if label == "" {
			label = conn
		}
		links = append(links, ui.Link{Label: label, URL: s.connURL(conn)})
	}
	if database != "" {
		links = append(links, ui.Link{Label: database, URL: s.dbURL(conn, database)})
	}
	if collection != "" {
		links = append(links, ui.Link{Label: collection, URL: s.collURL(conn, database, collection)})
	}
	return ui.Breadcrumbs(links...)
}

// fail maps service errors to responses. Missing databases and collections
// redirect up one level; targets are built from the path values only after
// they matched a configured connection.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error, conn, database string) {
	switch {
	case errors.Is(err, service.ErrUnknownConnection), errors.Is(err, service.ErrWrongKind):
		http.Error(w, "unknown connection", http.StatusNotFound)
	case errors.Is(err, service.ErrDatabaseNotFound):
		http.Redirect(w, r, s.connURL(conn), http.StatusFound)
	case errors.Is(err, service.ErrCollectionNotFound):
		http.Redirect(w, r, s.dbURL(conn, database), http.StatusFound)
	default:
		slog.Error("request failed", "path", r.URL.Path, "error", err)
		s.unreachable(w, r, conn)
	}
}

// unreachable explains in the normal layout that the server did not answer.
// Driver messages can name hosts or paths, so they stay in the log.
func (s *Server) unreachable(w http.ResponseWriter, r *http.Request, conn string) {
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true" {
		http.Error(w, "could not reach the database", http.StatusBadGateway)
		return
	}
	s.workspace(w, r, http.StatusBadGateway, "Connection failed", elem.Div(nil,
		elem.H2(nil, elem.Text("Cannot connect to "+s.backend.ConnectionName(conn))),
		elem.P(nil, elem.Text("The server did not answer or refused the login. Check the address and credentials of the connection; the server log has the details.")),
		elem.P(nil, elem.A(attrs.Props{attrs.Href: s.url("connections")}, elem.Text("Back to connections")))))
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, status int, title string, content elem.Node) {
	session := s.sessions.get(w, r)
	if flash := s.sessions.takeFlash(session); flash != "" {
		content = elem.Div(nil, elem.P(attrs.Props{attrs.Role: "status"}, elem.Text(flash)), content)
	}
	render(w, status, ui.Page(s.opts.BaseURL, title, session.CSRF, s.nav(r, session), ui.InjectCSRF(content, session.CSRF)).Render())
}

func (s *Server) databases(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	names, err := s.backend.Databases(r.Context(), conn)
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	links := make([]ui.Link, 0, len(names))
	for _, name := range names {
		links = append(links, ui.Link{Icon: "schema", Label: name, URL: s.dbURL(conn, name)})
	}
	s.workspace(w, r, http.StatusOK, conn, ui.DatabaseList(conn, s.crumbs(conn, "", ""), links, s.databaseControls(conn)...))
}

func (s *Server) collections(w http.ResponseWriter, r *http.Request) {
	conn, database := r.PathValue("conn"), r.PathValue("db")
	names, err := s.backend.Collections(r.Context(), conn, database)
	if err != nil {
		s.fail(w, r, err, conn, database)
		return
	}
	links := make([]ui.Link, 0, len(names))
	for _, name := range names {
		links = append(links, ui.Link{Icon: "documents", Label: name, URL: s.collURL(conn, database, name)})
	}
	extra := []elem.Node{ui.BucketList(s.bucketControls(r, conn, database), s.createBucketAction(conn, database))}
	extra = append(extra, s.collectionControls(r, conn, database)...)
	s.workspace(w, r, http.StatusOK, database, ui.CollectionList(database, s.crumbs(conn, database, ""), links, extra...))
}

// sortFromQuery reads sort[column]=1|-1 parameters, ordered by column name so
// the result is deterministic.
func sortFromQuery(values url.Values) (bson.D, map[string]int) {
	directions := map[string]int{}
	for key, list := range values {
		column, ok := strings.CutSuffix(strings.TrimPrefix(key, "sort["), "]")
		if !strings.HasPrefix(key, "sort[") || !ok || column == "" || len(list) == 0 {
			continue
		}
		if direction, err := strconv.Atoi(list[0]); err == nil && (direction == 1 || direction == -1) {
			directions[column] = direction
		}
	}
	columns := make([]string, 0, len(directions))
	for column := range directions {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	order := make(bson.D, 0, len(columns))
	for _, column := range columns {
		order = append(order, bson.E{Key: column, Value: int32(directions[column])})
	}
	return order, directions
}

var unsafeID = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func rowID(document bson.Raw, index int) string {
	value, err := document.LookupErr("_id")
	if err != nil {
		return fmt.Sprintf("doc-row-%d", index)
	}
	return "doc-" + unsafeID.ReplaceAllString(bsonfmt.FormatValue(value, 200), "-")
}

// searchFormFor builds the search form of a collection from its query string.
func searchFormFor(request service.DocumentsRequest, directions map[string]int) ui.Form {
	return ui.Form{
		Key: request.Key, Value: request.Value, Type: strings.ToUpper(request.Type), Query: request.Query,
		Projection: request.Projection, Order: request.Order, Aggregate: request.Aggregate, Sort: directions,
	}
}

// collectionQuery serves the search form for the query panel. The panel
// shows it next to the collection, whose #results the form fills.
func (s *Server) collectionQuery(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	values := r.URL.Query()
	request, directions := requestFromQuery(values)
	page := ui.CollectionPage{URL: s.collURL(conn, database, collection), Form: searchFormFor(request, directions), Table: values.Get("view") == "table"}
	render(w, http.StatusOK, ui.CollectionSearch(page).Render())
}

func (s *Server) collection(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	values := r.URL.Query()
	request, directions := requestFromQuery(values)
	base := s.collURL(conn, database, collection)
	view := ui.CollectionPage{
		Crumbs:      s.crumbs(conn, database, collection),
		Name:        collection,
		URL:         base,
		Form:        searchFormFor(request, directions),
		SortDir:     directions,
		ActionLabel: "Edit",
		SortURL: func(column string) string {
			next := url.Values{}
			for key, list := range values {
				if !strings.HasPrefix(key, "sort[") && key != "skip" && key != "order" {
					next[key] = list
				}
			}
			direction := 1
			if directions[column] == 1 {
				direction = -1
			}
			next.Set("sort["+column+"]", strconv.Itoa(direction))
			return base + "?" + next.Encode()
		},
	}

	view.Table = values.Get("view") == "table"
	view.DocumentsURL, view.TableURL = viewURL(base, values, ""), viewURL(base, values, "table")
	if s.opts.ReadOnly {
		view.ActionLabel = "View"
	} else {
		view.AddAction = base
		if r.URL.RawQuery != "" {
			view.AddAction += "?" + r.URL.RawQuery
		}
	}

	result, err := s.backend.Documents(r.Context(), conn, database, collection, request)
	status := http.StatusOK
	switch {
	case errors.Is(err, service.ErrBadQuery):
		status = http.StatusBadRequest
		view.Error = err.Error()
	case err != nil:
		s.fail(w, r, err, conn, database)
		return
	default:
		s.fill(&view, result, values, r.URL.RawQuery)
	}

	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "results" {
		render(w, status, ui.Results(view).Render())
		return
	}
	view.Manage = s.manageCollection(r, conn, database, collection)
	view.Exports = s.exportLinks(base, values)
	if len(s.storageChoices(r, true)) > 0 {
		for index := range view.Exports {
			view.Exports[index].SaveURL = s.saveURL(conn, strings.TrimPrefix(view.Exports[index].URL, strings.TrimSuffix(s.opts.BaseURL, "/")))
		}
	}
	view.PipelineURL = base + "/pipeline"
	view.SnippetURL = base + "/snippet"
	if r.URL.RawQuery != "" {
		view.SnippetURL += "?" + r.URL.RawQuery
	}
	s.workspace(w, r, status, collection, ui.Collection(view))
}

// viewURL is the collection URL with the same search and the given view
// ("" is the document view, the default).
func viewURL(base string, values url.Values, view string) string {
	next := url.Values{}
	for key, list := range values {
		next[key] = list
	}
	next.Del("view")
	if view != "" {
		next.Set("view", view)
	}
	if len(next) == 0 {
		return base
	}
	return base + "?" + next.Encode()
}

// fill converts a result page into table rows and pager links.
func (s *Server) fill(view *ui.CollectionPage, result service.DocumentsResult, values url.Values, query string) {
	seen := map[string]int{}
	for _, document := range result.Items {
		elements, err := document.Elements()
		if err != nil {
			continue
		}
		for _, element := range elements {
			if _, ok := seen[element.Key()]; !ok {
				seen[element.Key()] = len(view.Columns)
				view.Columns = append(view.Columns, element.Key())
			}
		}
	}
	for index, document := range result.Items {
		if !view.Table {
			card := ui.DocCard{ID: rowID(document, index), Body: ui.DocumentBody(document, s.opts.MaxPropSize)}
			if id, err := service.DocumentID(document); err == nil {
				card.Href = view.URL + "/" + url.PathEscape(id)
				if query != "" {
					card.Href += "?" + query
				}
			}
			view.Docs = append(view.Docs, card)
			continue
		}
		row := ui.Row{ID: rowID(document, index), Cells: make([]string, len(view.Columns))}
		if id, err := service.DocumentID(document); err == nil {
			row.Href = view.URL + "/" + url.PathEscape(id)
			if query != "" {
				row.Href += "?" + query
			}
		}
		for position, column := range view.Columns {
			if value, err := document.LookupErr(column); err == nil {
				row.Cells[position] = bsonfmt.FormatValue(value, s.opts.MaxPropSize)
			}
		}
		view.Rows = append(view.Rows, row)
	}
	view.Count, view.Skip, view.Limit = result.Count, result.Skip, result.Limit

	pageURL := func(skip int64) string {
		next := url.Values{}
		for key, list := range values {
			next[key] = list
		}
		next.Set("skip", strconv.FormatInt(skip, 10))
		return view.URL + "?" + next.Encode()
	}
	if result.Skip > 0 {
		view.PrevURL = pageURL(max(result.Skip-result.Limit, 0))
	}
	if result.Skip+int64(len(result.Items)) < result.Count {
		view.NextURL = pageURL(result.Skip + result.Limit)
	}
}

// requestFromQuery reads the collection view's search, sort and paging
// parameters. It is shared by the view and the exports so both select the same
// documents. The returned map holds the sort direction per column.
func requestFromQuery(values url.Values) (service.DocumentsRequest, map[string]int) {
	order, directions := sortFromQuery(values)
	skip, _ := strconv.ParseInt(values.Get("skip"), 10, 64)
	return service.DocumentsRequest{
		Key:        values.Get("key"),
		Value:      values.Get("value"),
		Type:       values.Get("type"),
		Query:      values.Get("query"),
		Projection: values.Get("projection"),
		Aggregate:  values.Get("runAggregate") == "on",
		Sort:       order,
		Order:      values.Get("order"),
		Skip:       max(skip, 0),
	}, directions
}

// exportLinks offers downloads of everything the current search selects; paging
// is dropped because exports are not paged.
func (s *Server) exportLinks(base string, values url.Values) []ui.Link {
	selection := url.Values{}
	for key, list := range values {
		if key != "skip" {
			selection[key] = list
		}
	}
	exact := url.Values{"canonical": {"on"}}
	for key, list := range selection {
		exact[key] = list
	}
	suffix := func(v url.Values) string {
		if len(v) == 0 {
			return ""
		}
		return "?" + v.Encode()
	}
	return []ui.Link{
		{Label: "JSON lines", URL: base + "/export" + suffix(selection)},
		{Label: "JSON array", URL: base + "/expArr" + suffix(selection)},
		{Label: "JSON lines (exact types)", URL: base + "/export" + suffix(exact)},
		{Label: "CSV", URL: base + "/expCsv" + suffix(selection)},
	}
}
