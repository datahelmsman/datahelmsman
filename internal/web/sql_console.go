package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) consoleURL(conn string) string {
	return s.url("c/" + url.PathEscape(conn) + "/console")
}

func (s *Server) sqlConsolePage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	script := r.URL.Query().Get("sql")
	if id := r.URL.Query().Get("script"); id != "" {
		if loaded, err := s.backend.ConsoleScript(s.principal(r), conn, id); err == nil {
			script = loaded.SQL
		}
	}
	var library elem.Node
	if s.backend.ScriptsAvailable() {
		library = s.library(r, conn, "", false)
	}
	form := ui.SQLConsoleForm(s.consoleURL(conn), script, library, s.consoleURL(conn)+"/words")
	if r.URL.Query().Get("panel") != "" {
		// The query panel loads the console on its own.
		render(w, http.StatusOK, ui.InjectCSRF(form, s.sessions.get(w, r).CSRF).Render())
		return
	}
	// Opened directly (a bookmark, a reload): the page only asks the client
	// to show the panel, which then loads the console.
	s.sqlPage(w, r, "Console", elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("The console is in the query panel below.")))
}

// firstLine shortens a script to one line for lists.
func firstLine(text string, limit int) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len([]rune(line)) > limit {
				return string([]rune(line)[:limit]) + "…"
			}
			return line
		}
	}
	return ""
}

// library builds the saved scripts and history block of the console.
func (s *Server) library(r *http.Request, conn, message string, oob bool) elem.Node {
	pr := s.principal(r)
	base := s.consoleURL(conn)
	saved, _ := s.backend.ConsoleScripts(pr, conn)
	history, _ := s.backend.ConsoleHistory(pr, conn)
	view := ui.ConsoleLibrary{SaveURL: base + "/scripts", ClearURL: base + "/history", Message: message, OOB: oob}
	for _, script := range saved {
		view.Saved = append(view.Saved, ui.ConsoleEntry{
			Label: script.Name, Title: firstLine(script.SQL, 300),
			LoadURL: base + "?panel=1&script=" + url.QueryEscape(script.ID), DeleteURL: base + "/scripts/" + url.PathEscape(script.ID),
		})
	}
	for _, script := range history {
		view.History = append(view.History, ui.ConsoleEntry{
			Label: firstLine(script.SQL, 80), Title: script.At.Local().Format("2006-01-02 15:04") + "  " + firstLine(script.SQL, 300),
			LoadURL: base + "?panel=1&script=" + url.QueryEscape(script.ID),
		})
	}
	return ui.SQLConsoleLibrary(view)
}

// sqlWords serves the names the console completes: SQL keywords are added by
// the script; this is the schema's tables and their columns.
func (s *Server) sqlWords(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	vocabulary, err := s.backend.SQLVocabulary(r.Context(), conn)
	if err != nil {
		s.sqlFail(w, r, err, conn)
		return
	}
	columns := vocabulary.Columns
	if columns == nil {
		columns = map[string][]string{}
	}
	tables := vocabulary.Tables
	if tables == nil {
		tables = []string{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"tables": tables, "columns": columns})
}

func (s *Server) sqlSaveScript(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	message := ""
	if _, err := s.backend.SaveConsoleScript(s.principal(r), conn, r.PostFormValue("script_name"), r.PostFormValue("sql")); err != nil {
		if !errors.Is(err, store.ErrScriptInvalid) {
			slog.Error("save script failed", "connection", conn, "error", err)
			http.Error(w, "could not save the script", http.StatusInternalServerError)
			return
		}
		message = strings.TrimPrefix(err.Error(), store.ErrScriptInvalid.Error()+": ")
	}
	render(w, http.StatusOK, s.library(r, conn, message, false).Render())
}

func (s *Server) sqlDeleteScript(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if err := s.backend.DeleteConsoleScript(s.principal(r), conn, r.PathValue("id")); err != nil {
		slog.Error("delete script failed", "connection", conn, "error", err)
		http.Error(w, "could not delete the script", http.StatusInternalServerError)
		return
	}
	render(w, http.StatusOK, s.library(r, conn, "", false).Render())
}

func (s *Server) sqlClearHistory(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if err := s.backend.ClearConsoleHistory(s.principal(r), conn); err != nil {
		slog.Error("clear history failed", "connection", conn, "error", err)
		http.Error(w, "could not clear the history", http.StatusInternalServerError)
		return
	}
	render(w, http.StatusOK, s.library(r, conn, "", false).Render())
}

// sqlConsoleRun runs or checks the script and answers with the result area.
// Problems with the script itself come back as 200 fragments so htmx always
// swaps them in; only infrastructure failures use error statuses.
func (s *Server) sqlConsoleRun(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	request := sqldb.ConsoleRequest{
		SQL:       r.PostFormValue("sql"),
		Confirmed: r.PostFormValue("confirmed") == "1",
		CheckOnly: r.PostFormValue("mode") == "check",
		Explain:   r.PostFormValue("mode") == "explain",
		ReadOnly:  s.opts.ReadOnly,
		NoDelete:  s.opts.NoDelete,
	}
	result, err := s.backend.SQLConsole(r.Context(), conn, request)
	switch {
	case errors.Is(err, sqldb.ErrNeedsConfirmation):
		render(w, http.StatusOK, ui.SQLConsoleConfirm(s.consoleURL(conn), result.Warnings).Render())
	case errors.Is(err, sqldb.ErrBadSQL), errors.Is(err, sqldb.ErrForbidden):
		render(w, http.StatusOK, ui.FormError(err.Error()).Render())
	case err != nil:
		s.sqlFail(w, r, err, conn)
	default:
		node := ui.SQLConsoleResults(consoleViews(result), s.consoleURL(conn)+"/export")
		if !request.CheckOnly && s.backend.ScriptsAvailable() {
			_ = s.backend.RecordConsoleRun(s.principal(r), conn, request.SQL) // history is a convenience
			node = elem.Div(nil, node, s.library(r, conn, "", true))
		}
		render(w, http.StatusOK, ui.InjectCSRF(node, s.sessions.get(w, r).CSRF).Render())
	}
}

func consoleViews(result sqldb.ConsoleResult) []ui.SQLStatementResult {
	views := make([]ui.SQLStatementResult, 0, len(result.Results))
	for _, statement := range result.Results {
		view := ui.SQLStatementResult{
			Text: statement.Text, Kind: statement.Kind, Warnings: statement.Warnings, HasRows: statement.HasRows,
			Truncated: statement.Truncated, Checked: statement.Checked, Err: statement.Err,
		}
		for _, column := range statement.Columns {
			view.Columns = append(view.Columns, ui.SQLGridColumn{Name: column.Name, Type: column.Type})
		}
		for _, row := range statement.Rows {
			cells := make([]ui.SQLCell, len(row))
			for index, cell := range row {
				cells[index] = ui.SQLCell{Text: cell.Text, Null: cell.Null, Binary: cell.Binary, Truncated: cell.Truncated}
			}
			view.Rows = append(view.Rows, cells)
		}
		elapsed := statement.Elapsed.Round(time.Millisecond / 10).String()
		switch {
		case statement.HasRows:
			view.Summary = plural(len(statement.Rows), "row") + " · " + elapsed
		case statement.Affected >= 0:
			view.Summary = plural(int(statement.Affected), "row") + " affected · " + elapsed
		default:
			view.Summary = "done · " + elapsed
		}
		views = append(views, view)
	}
	return views
}
