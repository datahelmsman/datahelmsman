package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/auth"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

type contextKey struct{}

// currentUser is the signed-in user the gate put into the request context.
func currentUser(r *http.Request) (store.User, bool) {
	user, ok := r.Context().Value(contextKey{}).(store.User)
	return user, ok
}

func (s *Server) nav(r *http.Request, _ *Session) *ui.Nav {
	user, ok := currentUser(r)
	if !ok {
		return nil
	}
	return &ui.Nav{Email: user.Email, Admin: user.IsAdmin(), LogoutAction: s.url("logout"), Single: s.opts.Desktop != nil}
}

// gate lets only signed-in, active users through and keeps the user in the
// request context. The account is read on every request, so disabling it
// takes effect at once.
func (s *Server) gate(next http.Handler) http.Handler {
	if s.opts.Accounts == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session := s.sessions.load(r)
		if session == nil || s.sessions.userID(session) == "" {
			http.Redirect(w, r, s.url("login"), http.StatusFound)
			return
		}
		user, err := s.opts.Accounts.User(s.sessions.userID(session))
		if err != nil || user.Status != store.StatusActive {
			s.sessions.destroy(r)
			http.Redirect(w, r, s.url("login"), http.StatusFound)
			return
		}
		// A temporary password has to be replaced before anything else.
		if user.MustChangePassword && r.URL.Path != "/account" && r.URL.Path != "/account/password" && r.URL.Path != "/logout" {
			http.Redirect(w, r, s.url("account"), http.StatusFound)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, user)))
	})
}

func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user, ok := currentUser(r); !ok || !user.IsAdmin() {
			http.Error(w, "admin rights required", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// checkCSRF is for the pages outside the gate, which still need the token.
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) *Session {
	session := s.sessions.load(r)
	if session == nil || !tokensMatch(session.CSRF, requestToken(r)) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return nil
	}
	return session
}

func (s *Server) authPage(w http.ResponseWriter, r *http.Request, title string, content func(session *Session, message string) elem.Node) {
	session := s.sessions.get(w, r)
	message := s.sessions.takeFlash(session)
	render(w, http.StatusOK, ui.Page(s.opts.BaseURL, title, session.CSRF, nil, content(session, message)).Render())
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	s.authPage(w, r, "Sign in", func(session *Session, message string) elem.Node {
		var passkey *ui.PasskeyLogin
		if s.opts.Passkeys {
			passkey = &ui.PasskeyLogin{BeginURL: s.url("login/passkey/begin"), FinishURL: s.url("login/passkey/finish"), Origin: s.opts.PublicOrigin}
		}
		return ui.SignIn(s.url("login"), s.url("register"), session.CSRF, message, s.opts.AllowRegistration, passkey)
	})
}

func (s *Server) secondFactorPage(w http.ResponseWriter, r *http.Request) {
	session := s.sessions.get(w, r)
	if s.sessions.pending(session) == "" {
		http.Redirect(w, r, s.url("login"), http.StatusFound)
		return
	}
	s.authPage(w, r, "Two-factor authentication", func(session *Session, message string) elem.Node {
		return ui.SecondFactor(s.url("login/2fa"), session.CSRF, message)
	})
}

func (s *Server) secondFactor(w http.ResponseWriter, r *http.Request) {
	session := s.checkCSRF(w, r)
	if session == nil {
		return
	}
	userID := s.sessions.pending(session)
	if userID == "" {
		s.sessions.setFlash(session, "Please sign in again.")
		http.Redirect(w, r, s.url("login"), http.StatusFound)
		return
	}
	err := s.opts.Accounts.VerifySecondFactor(userID, r.PostFormValue("code"))
	switch {
	case err == nil:
		fresh := s.sessions.regenerate(w, r)
		s.sessions.signIn(fresh, userID)
		http.Redirect(w, r, s.url("/"), http.StatusFound)
	case errors.Is(err, auth.ErrInvalidCode):
		if !s.sessions.failPending(session) {
			s.sessions.setFlash(session, "Too many wrong codes. Please sign in again.")
			http.Redirect(w, r, s.url("login"), http.StatusFound)
			return
		}
		s.sessions.setFlash(session, err.Error())
		http.Redirect(w, r, s.url("login/2fa"), http.StatusFound)
	default:
		slog.Error("second factor failed", "error", err)
		http.Error(w, "sign-in is unavailable", http.StatusInternalServerError)
	}
}

func (s *Server) registerPage(w http.ResponseWriter, r *http.Request) {
	s.authPage(w, r, "Create an account", func(session *Session, message string) elem.Node {
		return ui.Register(s.url("register"), s.url("login"), session.CSRF, message)
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	session := s.checkCSRF(w, r)
	if session == nil {
		return
	}
	user, err := s.opts.Accounts.Authenticate(r.PostFormValue("email"), r.PostFormValue("password"))
	switch {
	case err == nil && user.TOTPEnabled:
		s.sessions.setPending(session, user.ID)
		http.Redirect(w, r, s.url("login/2fa"), http.StatusFound)
	case err == nil:
		fresh := s.sessions.regenerate(w, r)
		s.sessions.signIn(fresh, user.ID)
		http.Redirect(w, r, s.url("/"), http.StatusFound)
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrPending), errors.Is(err, auth.ErrDisabled):
		s.sessions.setFlash(session, err.Error())
		http.Redirect(w, r, s.url("login"), http.StatusFound)
	default:
		slog.Error("sign-in failed", "error", err)
		http.Error(w, "sign-in is unavailable", http.StatusInternalServerError)
	}
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	session := s.checkCSRF(w, r)
	if session == nil {
		return
	}
	user, err := s.opts.Accounts.Register(r.PostFormValue("email"), r.PostFormValue("password"))
	switch {
	case err == nil && user.Status == store.StatusActive:
		fresh := s.sessions.regenerate(w, r)
		s.sessions.signIn(fresh, user.ID)
		s.sessions.setFlash(fresh, "Welcome! You are the first user, so you are the admin.")
		http.Redirect(w, r, s.url("/"), http.StatusFound)
	case err == nil, errors.Is(err, auth.ErrEmailTaken):
		// An address that is taken gets the same answer, so the form does not
		// tell strangers who has an account.
		s.sessions.setFlash(session, "Account created. An admin has to approve it before you can sign in.")
		http.Redirect(w, r, s.url("login"), http.StatusFound)
	case errors.Is(err, auth.ErrInvalidEmail), errors.Is(err, auth.ErrWeakPassword), errors.Is(err, auth.ErrRegistrationClosed):
		s.sessions.setFlash(session, err.Error())
		http.Redirect(w, r, s.url("register"), http.StatusFound)
	default:
		slog.Error("registration failed", "error", err)
		http.Error(w, "registration is unavailable", http.StatusInternalServerError)
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.sessions.destroy(r)
	s.sessions.forget(w, r)
	http.Redirect(w, r, s.url("login"), http.StatusFound)
}

func (s *Server) accountPage(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	factor := ui.TwoFactor{
		Available: s.opts.TwoFactor, Enabled: user.TOTPEnabled, CodesLeft: auth.RecoveryCodesLeft(user),
		SetupAction: s.url("account/2fa/setup"), DisableAction: s.url("account/2fa/disable"), RecoveryAction: s.url("account/2fa/recovery"),
	}
	passkeys := ui.Passkeys{Available: s.opts.Passkeys, BeginURL: s.url("account/passkeys/begin"), FinishURL: s.url("account/passkeys/finish"), Origin: s.opts.PublicOrigin}
	for _, passkey := range user.Passkeys {
		row := ui.PasskeyRow{Name: passkey.Name, Created: passkey.CreatedAt.Format("2006-01-02"), DeleteAction: s.url("account/passkeys/" + passkey.ID)}
		if !passkey.LastUsedAt.IsZero() {
			row.LastUsed = passkey.LastUsedAt.Format("2006-01-02")
		}
		passkeys.Rows = append(passkeys.Rows, row)
	}
	agents := ui.AgentToken{Available: s.opts.Agents != nil, CreateAction: s.url("account/agent-token"), RevokeAction: s.url("account/agent-token/revoke")}
	if user.AgentTokenHash != "" {
		agents.Created = user.AgentTokenAt.Format("2006-01-02")
	}
	s.page(w, r, http.StatusOK, "Account", ui.Account(user.Email, s.url("account/password"), user.MustChangePassword, factor, passkeys, agents))
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	err := s.opts.Accounts.ChangePassword(user.ID, r.PostFormValue("current"), r.PostFormValue("next"))
	switch {
	case err == nil:
		s.sessions.dropUser(user.ID, s.sessions.load(r)) // other devices sign in again
		s.redirectWithFlash(w, r, s.url("/"), "Password changed.")
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrWeakPassword):
		s.redirectWithFlash(w, r, s.url("account"), err.Error())
	default:
		slog.Error("change password failed", "error", err)
		http.Error(w, "could not change the password", http.StatusInternalServerError)
	}
}

func (s *Server) usersPage(w http.ResponseWriter, r *http.Request) {
	actor, _ := currentUser(r)
	users, err := s.opts.Accounts.Users(actor)
	if err != nil {
		slog.Error("list users failed", "error", err)
		http.Error(w, "could not list users", http.StatusInternalServerError)
		return
	}
	rows := make([]ui.UserRow, 0, len(users))
	for _, user := range users {
		base := s.url("admin/users/" + user.ID)
		row := ui.UserRow{ID: user.ID, Email: user.Email, Role: string(user.Role), Status: string(user.Status), Self: user.ID == actor.ID, DeleteAction: base}
		if user.Status != store.StatusActive {
			row.Actions = append(row.Actions, ui.Link{Label: "Approve", URL: base + "/approve"})
		} else {
			row.Actions = append(row.Actions, ui.Link{Label: "Disable", URL: base + "/disable"})
		}
		if user.Role == store.RoleAdmin {
			row.Actions = append(row.Actions, ui.Link{Label: "Make user", URL: base + "/make-user"})
		} else {
			row.Actions = append(row.Actions, ui.Link{Label: "Make admin", URL: base + "/make-admin"})
		}
		row.Actions = append(row.Actions, ui.Link{Label: "Reset password", URL: base + "/reset-password"})
		if user.TOTPEnabled || len(user.Passkeys) > 0 {
			row.Actions = append(row.Actions, ui.Link{Label: "Reset 2FA and passkeys", URL: base + "/reset-2fa"})
		}
		rows = append(rows, row)
	}
	s.page(w, r, http.StatusOK, "Users", ui.Users(rows))
}

func (s *Server) userAction(w http.ResponseWriter, r *http.Request) {
	actor, _ := currentUser(r)
	id, action := r.PathValue("id"), r.PathValue("action")
	back := s.url("admin/users")
	var err error
	var message string
	switch action {
	case "approve":
		err, message = s.opts.Accounts.Approve(actor, id), "Account approved."
	case "disable":
		err, message = s.opts.Accounts.Disable(actor, id), "Account disabled."
	case "make-admin":
		err, message = s.opts.Accounts.SetRole(actor, id, store.RoleAdmin), "The user is an admin now."
	case "make-user":
		err, message = s.opts.Accounts.SetRole(actor, id, store.RoleUser), "The user is a normal user now."
	case "reset-2fa":
		err, message = s.opts.Accounts.ResetSecondFactor(actor, id), "Two-factor authentication was removed from the account."
	case "reset-password":
		var temporary string
		temporary, err = s.opts.Accounts.ResetPassword(actor, id)
		if err == nil {
			s.sessions.dropUser(id, nil)
		}
		message = "Temporary password (shown once, the user must change it at the next sign-in): " + temporary
	default:
		http.NotFound(w, r)
		return
	}
	s.finishUser(w, r, err, back, message)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	actor, _ := currentUser(r)
	id := r.PathValue("id")
	err := s.opts.Accounts.Delete(actor, id)
	if err == nil {
		s.sessions.dropUser(id, nil)
		if cleanup := s.backend.RemoveConnectionsOf(id); cleanup != nil {
			slog.Error("remove connections of a deleted user", "user", id, "error", cleanup)
		}
	}
	s.finishUser(w, r, err, s.url("admin/users"), "Account deleted.")
}

func (s *Server) finishUser(w http.ResponseWriter, r *http.Request, err error, back, message string) {
	switch {
	case err == nil:
		s.redirectWithFlash(w, r, back, message)
	case errors.Is(err, auth.ErrLastAdmin):
		s.formError(w, r, http.StatusConflict, "That would leave no active admin.", back)
	case errors.Is(err, auth.ErrUserNotFound):
		s.redirectWithFlash(w, r, back, "That account no longer exists.")
	case errors.Is(err, auth.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	default:
		slog.Error("user change failed", "error", err)
		http.Error(w, "could not change the account", http.StatusInternalServerError)
	}
}

func (s *Server) setupTOTP(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	secretText, uri, err := s.opts.Accounts.BeginTOTP(user.ID)
	if err != nil {
		s.twoFactorFailure(w, r, err)
		return
	}
	s.page(w, r, http.StatusOK, "Set up two-factor authentication", ui.TOTPSetup(secretText, uri, s.url("account/2fa/enable")))
}

func (s *Server) enableTOTP(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	codes, err := s.opts.Accounts.EnableTOTP(user.ID, r.PostFormValue("code"))
	if err != nil {
		s.twoFactorFailure(w, r, err)
		return
	}
	s.showRecoveryCodes(w, r, codes)
}

func (s *Server) disableTOTP(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	if err := s.opts.Accounts.DisableTOTP(user.ID, r.PostFormValue("password")); err != nil {
		s.twoFactorFailure(w, r, err)
		return
	}
	s.redirectWithFlash(w, r, s.url("account"), "Two-factor authentication is off.")
}

func (s *Server) newRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	codes, err := s.opts.Accounts.RegenerateRecoveryCodes(user.ID, r.PostFormValue("password"))
	if err != nil {
		s.twoFactorFailure(w, r, err)
		return
	}
	s.showRecoveryCodes(w, r, codes)
}

// showRecoveryCodes renders the codes in the response itself, never in a
// redirect target or the session, and tells caches not to keep the page.
func (s *Server) showRecoveryCodes(w http.ResponseWriter, r *http.Request, codes []string) {
	w.Header().Set("Cache-Control", "no-store")
	s.page(w, r, http.StatusOK, "Recovery codes", ui.RecoveryCodes(codes, s.url("account")))
}

func (s *Server) twoFactorFailure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCode), errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrNoSetup),
		errors.Is(err, auth.ErrAlreadyOn), errors.Is(err, auth.ErrNotEnabled), errors.Is(err, auth.ErrNoSecretBox):
		s.redirectWithFlash(w, r, s.url("account"), err.Error())
	default:
		slog.Error("two-factor change failed", "error", err)
		http.Error(w, "could not change two-factor authentication", http.StatusInternalServerError)
	}
}
