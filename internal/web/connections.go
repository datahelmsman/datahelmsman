package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// managesConnection reports the routes that change a connection itself; the
// service decides who may do that, so they skip the "may use" check.
func managesConnection(pattern string) bool {
	switch pattern {
	case "PUT /c/{conn}", "DELETE /c/{conn}", "GET /c/{conn}/edit", "DELETE /c/{conn}/file":
		return true
	}
	return false
}

func (s *Server) principal(r *http.Request) service.Principal {
	user, _ := currentUser(r)
	return service.Principal{ID: user.ID, Admin: user.IsAdmin()}
}

// withConnection refuses requests for a connection the user may not use. An
// unknown id and a foreign private one look the same.
func (s *Server) withConnection(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.Accounts != nil && !s.backend.CanUse(s.principal(r), r.PathValue("conn")) {
			http.Error(w, "unknown connection", http.StatusNotFound)
			return
		}
		next(w, r)
	}
}

// connectionRows prepares the list entries. The URI is only ever shown redacted.
func (s *Server) connectionRows(views []service.ConnectionView) []ui.ConnectionRow {
	rows := make([]ui.ConnectionRow, 0, len(views))
	for _, view := range views {
		row := ui.ConnectionRow{
			ID: view.ID, Kind: view.EffectiveKind(), Name: view.Name, URI: view.Redacted(), ReadOnly: view.ReadOnly, Shared: view.Shared,
			Fixed: view.Fixed, Owner: view.OwnerEmail, Mine: view.Mine, Agent: view.Agent,
		}
		if view.SSH != nil {
			row.Via = view.SSH.User + "@" + view.SSH.Host
		}
		base := strings.TrimSuffix(s.connURL(view.ID), "/")
		if !s.opts.ReadOnly && view.CanEdit {
			row.EditURL = base + "/edit"
		}
		if !s.opts.ReadOnly && !s.opts.NoDelete && view.CanDelete {
			row.DeleteAction = base
			if view.EffectiveKind() == config.KindSQLite && !view.ReadOnly {
				row.DeleteFileAction = base + "/file"
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func (s *Server) addConnection(w http.ResponseWriter, r *http.Request) {
	connection := config.Connection{
		Kind:     r.PostFormValue("kind"),
		Name:     strings.TrimSpace(r.PostFormValue("name")),
		URI:      strings.TrimSpace(r.PostFormValue("uri")),
		ReadOnly: r.PostFormValue("read_only") != "",
		Shared:   r.PostFormValue("shared") != "",
	}
	if s.offersAgents() {
		connection.Agent = r.PostFormValue("agent")
	}
	if change, ok := tunnelChange(r); ok && change.Enabled {
		connection.SSH = &change.Config
	}
	var err error
	if connection.Kind == config.KindSQLite && r.PostFormValue("create") != "" {
		err = s.backend.CreateSQLiteDatabase(s.principal(r), connection)
	} else {
		err = s.backend.AddConnection(s.principal(r), connection)
	}
	s.finish(w, r, err, "", "", "", s.url("/"), s.url("/"), "Connection saved!")
}

func (s *Server) updateConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("conn")
	change, _ := tunnelChange(r)
	err := s.backend.UpdateConnectionTunnel(s.principal(r), id, strings.TrimSpace(r.PostFormValue("uri")), r.PostFormValue("read_only") != "", r.PostFormValue("shared") != "", &change)
	if _, sent := r.PostForm["agent"]; sent && s.offersAgents() && err == nil {
		err = s.backend.SetAgentAccess(s.principal(r), id, r.PostFormValue("agent"))
	}
	s.finish(w, r, err, id, "", "", s.url("/"), s.connURL(id)+"edit", "Connection saved!")
}

func (s *Server) removeConnection(w http.ResponseWriter, r *http.Request) {
	err := s.backend.RemoveConnection(s.principal(r), r.PathValue("conn"))
	back := s.url("/")
	if r.URL.Query().Get("from") == "admin" {
		back = s.url("admin/connections")
	}
	s.finish(w, r, err, "", "", "", back, back, "Connection removed!")
}

func (s *Server) editConnectionPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("conn")
	if s.opts.ReadOnly {
		s.redirectWithFlash(w, r, s.url("/"), "Application is running in read-only mode!")
		return
	}
	for _, view := range s.backend.VisibleConnections(s.principal(r)) {
		if view.ID != id {
			continue
		}
		if !view.CanEdit {
			s.redirectWithFlash(w, r, s.url("/"), "This connection cannot be edited.")
			return
		}
		action := strings.TrimSuffix(s.connURL(id), "/")
		s.workspace(w, r, http.StatusOK, "Edit "+view.Name, elem.Div(nil,
			s.crumbs(id, "", ""),
			elem.H1(nil, elem.Text("Edit connection "+view.Name)),
			elem.P(nil, elem.Text("Current server: "+view.Redacted())),
			ui.ErrorSlot(),
			ui.ConnectionForm("put", action, view.Name, view.EffectiveKind(), view.ReadOnly, view.Shared, view.Agent, sshForm(view.SSH), s.opts.Desktop != nil, s.offersAgents()),
		))
		return
	}
	http.Error(w, "unknown connection", http.StatusNotFound)
}

func (s *Server) adminConnectionsPage(w http.ResponseWriter, r *http.Request) {
	views, err := s.backend.AllConnections(s.principal(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	rows := s.connectionRows(views)
	for index := range rows {
		rows[index].EditURL = ""
		if rows[index].DeleteAction != "" {
			rows[index].DeleteAction += "?from=admin"
		}
	}
	s.page(w, r, http.StatusOK, "All connections", ui.AdminConnections(rows))
}

// tunnelChange reads the SSH fields of the connection form. The bool is false
// when the form carries none (an API client that predates tunnels).
func tunnelChange(r *http.Request) (service.TunnelChange, bool) {
	_ = r.ParseForm()
	if _, ok := r.PostForm["ssh_host"]; !ok {
		return service.TunnelChange{}, false
	}
	port, _ := strconv.Atoi(strings.TrimSpace(r.PostFormValue("ssh_port")))
	return service.TunnelChange{
		Enabled: r.PostFormValue("ssh") != "",
		Config: tunnel.Config{
			Host: strings.TrimSpace(r.PostFormValue("ssh_host")), Port: port, User: strings.TrimSpace(r.PostFormValue("ssh_user")),
			Auth: r.PostFormValue("ssh_auth"), Password: r.PostFormValue("ssh_password"),
			PrivateKey: strings.TrimSpace(r.PostFormValue("ssh_key")), Passphrase: r.PostFormValue("ssh_passphrase"),
			HostKey: strings.TrimSpace(r.PostFormValue("ssh_hostkey")),
		},
	}, true
}

// sshForm prepares the non-secret tunnel fields for the edit form.
func sshForm(c *tunnel.Config) ui.SSHForm {
	if c == nil {
		return ui.SSHForm{}
	}
	port := ""
	if c.Port != 0 {
		port = strconv.Itoa(c.Port)
	}
	return ui.SSHForm{Enabled: true, Host: c.Host, Port: port, User: c.User, Auth: c.Auth, HostKey: c.HostKey}
}
