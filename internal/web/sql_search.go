package web

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// sqlSearch finds tables and columns by name. It reads the catalogue only.
func (s *Server) sqlSearch(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(query) > 100 {
		http.Error(w, "query too long", http.StatusBadRequest)
		return
	}
	result, err := s.backend.SQLSearch(r.Context(), conn, query)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	hits := make([]ui.SQLSearchHit, 0, len(result.Hits))
	for _, hit := range result.Hits {
		hits = append(hits, ui.SQLSearchHit{
			Schema: hit.Schema, Table: hit.Table, Column: hit.Column, View: hit.View,
			URL: s.sqlTableURL(conn, hit.Schema, hit.Table),
		})
	}
	action := s.url("c/" + conn + "/search")
	s.sqlPage(w, r, "Search", elem.Div(nil, ui.SQLSearchView(action, query, hits, result.Truncated)))
}
