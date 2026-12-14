package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/snippet"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// snippetLanguage reads ?lang=, falling back to Go.
func snippetLanguage(r *http.Request) string {
	if id := r.URL.Query().Get("lang"); snippet.Known(id) {
		return id
	}
	return snippet.Go
}

// languageLinks lists every language; the chosen one is active. The other
// parameters of the current URL are kept.
func languageLinks(base string, values url.Values, current string) []ui.SnippetLanguage {
	links := make([]ui.SnippetLanguage, 0, len(snippet.Languages))
	for _, language := range snippet.Languages {
		next := url.Values{}
		for key, list := range values {
			next[key] = list
		}
		next.Set("lang", language.ID)
		links = append(links, ui.SnippetLanguage{Label: language.Label, URL: base + "?" + next.Encode(), Active: language.ID == current})
	}
	return links
}

// mongoSnippet shows the current collection search as a program.
func (s *Server) mongoSnippet(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	values := r.URL.Query()
	request, _ := requestFromQuery(values)
	language := snippetLanguage(r)
	query, err := s.backend.QueryJSON(request)
	if err != nil {
		if errors.Is(err, service.ErrBadQuery) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.fail(w, r, err, conn, database)
		return
	}
	code, _ := snippet.Mongo(language, snippet.MongoSpec{
		Database: database, Collection: collection, Filter: query.Filter, Projection: query.Projection,
		Sort: query.Sort, Pipeline: query.Pipeline, Limit: query.Limit,
	})
	base := s.collURL(conn, database, collection) + "/snippet"
	back := s.collURL(conn, database, collection)
	if r.URL.RawQuery != "" {
		selection := url.Values{}
		for key, list := range values {
			if key != "lang" {
				selection[key] = list
			}
		}
		if len(selection) > 0 {
			back += "?" + selection.Encode()
		}
	}
	view := ui.SnippetView("Code for "+collection, languageLinks(base, values, language), code, back)
	s.workspace(w, r, http.StatusOK, "Code · "+collection, elem.Div(nil, s.crumbs(conn, database, collection), view))
}

// sqlSnippet shows the table's current data view as a program.
func (s *Server) sqlSnippet(w http.ResponseWriter, r *http.Request) {
	conn, schema, table := r.PathValue("conn"), r.PathValue("schema"), r.PathValue("table")
	values := r.URL.Query()
	view := parseSQLView(values)
	statement, err := s.backend.SQLSelect(r.Context(), conn, schema, table, sqldb.ReadRequest{
		Where: view.where, OrderBy: view.order, Sort: sortKeys(view), Match: view.match, Limit: 100,
	})
	switch {
	case errors.Is(err, sqldb.ErrBadFilter):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		s.sqlFail(w, r, err, conn)
		return
	}
	language := snippetLanguage(r)
	code, ok := snippet.SQL(language, snippet.SQLSpec{Kind: s.backend.ConnectionKind(conn), Statement: statement})
	if !ok {
		http.Error(w, "no snippet for this connection", http.StatusNotFound)
		return
	}
	base := s.sqlTableURL(conn, schema, table) + "/snippet"
	back := withQuery(s.sqlTableURL(conn, schema, table), view.values())
	body := ui.SnippetView("Code for "+schema+"."+table, languageLinks(base, values, language), code, back)
	s.sqlPage(w, r, "Code · "+table, body)
}
