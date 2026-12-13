package web

import (
	"net/http"
	"strings"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) addConnection(w http.ResponseWriter, r *http.Request) {
	err := s.backend.AddConnection(config.Connection{
		Name:     strings.TrimSpace(r.PostFormValue("name")),
		URI:      strings.TrimSpace(r.PostFormValue("uri")),
		ReadOnly: r.PostFormValue("read_only") != "",
	})
	s.finish(w, r, err, "", "", "", s.url("/"), s.url("/"), "Connection saved!")
}

func (s *Server) updateConnection(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("conn")
	err := s.backend.UpdateConnection(name, strings.TrimSpace(r.PostFormValue("uri")), r.PostFormValue("read_only") != "")
	s.finish(w, r, err, name, "", "", s.url("/"), s.connURL(name)+"edit", "Connection saved!")
}

func (s *Server) removeConnection(w http.ResponseWriter, r *http.Request) {
	err := s.backend.RemoveConnection(r.PathValue("conn"))
	s.finish(w, r, err, "", "", "", s.url("/"), s.url("/"), "Connection removed!")
}

func (s *Server) editConnectionPage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("conn")
	if s.opts.ReadOnly || s.backend.IsFixed(name) {
		s.redirectWithFlash(w, r, s.url("/"), "This connection cannot be edited.")
		return
	}
	for _, connection := range s.backend.Connections() {
		if connection.Name != name {
			continue
		}
		action := strings.TrimSuffix(s.connURL(name), "/")
		s.page(w, r, http.StatusOK, "Edit "+name, elem.Div(nil,
			s.crumbs(name, "", ""),
			elem.H1(nil, elem.Text("Edit connection "+name)),
			elem.P(nil, elem.Text("Current server: "+connection.Redacted())),
			ui.ErrorSlot(),
			ui.ConnectionForm("put", action, name, connection.ReadOnly),
		))
		return
	}
	http.Error(w, "unknown connection", http.StatusNotFound)
}
