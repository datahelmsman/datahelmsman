package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// offersAgents reports whether agents can reach this instance: the desktop
// app over its local socket, a server over HTTP.
func (s *Server) offersAgents() bool { return s.opts.Desktop != nil || s.opts.Agents != nil }

// agentEndpoint serves agents. It takes a bearer token and nothing else, so a
// browser cannot be tricked into calling it and no CSRF token is needed.
func (s *Server) agentEndpoint(w http.ResponseWriter, r *http.Request) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	user, err := s.opts.Accounts.AgentUser(token)
	if !found || err != nil {
		if err != nil && !errors.Is(err, auth.ErrBadAgentToken) {
			slog.Error("check agent token", "error", err)
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "a valid agent token is required", http.StatusUnauthorized)
		return
	}
	s.opts.Agents(user.ID).ServeHTTP(w, r)
}

func (s *Server) newAgentToken(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	token, err := s.opts.Accounts.NewAgentToken(user.ID, r.PostFormValue("current"))
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		s.redirectWithFlash(w, r, s.url("account"), err.Error())
	case err != nil:
		slog.Error("create agent token", "error", err)
		http.Error(w, "could not create the token", http.StatusInternalServerError)
	default:
		slog.Info("agent token created", "user", user.ID)
		w.Header().Set("Cache-Control", "no-store")
		s.page(w, r, http.StatusOK, "Agent token", ui.NewAgentToken(token, s.url("mcp"), s.url("account")))
	}
}

func (s *Server) revokeAgentToken(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	if err := s.opts.Accounts.RevokeAgentToken(user.ID); err != nil {
		slog.Error("revoke agent token", "error", err)
		http.Error(w, "could not revoke the token", http.StatusInternalServerError)
		return
	}
	s.redirectWithFlash(w, r, s.url("account"), "Agent token revoked.")
}
