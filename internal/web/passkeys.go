package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/datahelmsman/datahelmsman/internal/auth"
)

const maxCeremonyBody = 64 << 10

// jsonReply writes a small JSON object; the passkey script reads it.
func jsonReply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func jsonOptions(w http.ResponseWriter, options []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(options)
}

// ceremonyError answers a failed passkey step. Details of a failed
// verification go to the log, not to the browser.
func ceremonyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrNoPasskeys):
		jsonReply(w, http.StatusNotFound, map[string]string{"error": "Passkeys are not available."})
	case errors.Is(err, auth.ErrPasskeyName), errors.Is(err, auth.ErrPending), errors.Is(err, auth.ErrDisabled):
		jsonReply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, auth.ErrPasskeyFailed):
		slog.Warn("passkey verification failed", "error", err)
		jsonReply(w, http.StatusBadRequest, map[string]string{"error": "The passkey could not be verified."})
	default:
		slog.Error("passkey step failed", "error", err)
		jsonReply(w, http.StatusInternalServerError, map[string]string{"error": "Something went wrong."})
	}
}

func (s *Server) passkeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	options, state, err := s.opts.Accounts.BeginPasskeyRegistration(user.ID)
	if err != nil {
		ceremonyError(w, err)
		return
	}
	s.sessions.setWebAuthn(s.sessions.get(w, r), state)
	jsonOptions(w, options)
}

func (s *Server) passkeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	session := s.sessions.get(w, r)
	state := s.sessions.takeWebAuthn(session)
	if state == nil {
		jsonReply(w, http.StatusBadRequest, map[string]string{"error": "The request expired. Please try again."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCeremonyBody)
	if err := s.opts.Accounts.FinishPasskeyRegistration(user.ID, state, r.URL.Query().Get("name"), r); err != nil {
		ceremonyError(w, err)
		return
	}
	s.sessions.setFlash(session, "Passkey added.")
	jsonReply(w, http.StatusOK, map[string]string{"redirect": s.url("account")})
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	err := s.opts.Accounts.DeletePasskey(user.ID, r.PathValue("id"))
	if err != nil && !errors.Is(err, auth.ErrNoPasskeys) {
		slog.Error("delete passkey failed", "error", err)
		http.Error(w, "could not delete the passkey", http.StatusInternalServerError)
		return
	}
	s.redirectWithFlash(w, r, s.url("account"), "Passkey removed.")
}

func (s *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	session := s.checkCSRF(w, r)
	if session == nil {
		return
	}
	options, state, err := s.opts.Accounts.BeginPasskeyLogin()
	if err != nil {
		ceremonyError(w, err)
		return
	}
	s.sessions.setWebAuthn(session, state)
	jsonOptions(w, options)
}

func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	session := s.checkCSRF(w, r)
	if session == nil {
		return
	}
	state := s.sessions.takeWebAuthn(session)
	if state == nil {
		jsonReply(w, http.StatusBadRequest, map[string]string{"error": "The request expired. Please try again."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCeremonyBody)
	user, err := s.opts.Accounts.FinishPasskeyLogin(state, r)
	if err != nil {
		ceremonyError(w, err)
		return
	}
	fresh := s.sessions.regenerate(w, r)
	s.sessions.signIn(fresh, user.ID)
	jsonReply(w, http.StatusOK, map[string]string{"redirect": s.url("/")})
}
