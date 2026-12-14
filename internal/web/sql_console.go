package web

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) consoleURL(conn string) string {
	return s.url("c/" + url.PathEscape(conn) + "/console")
}

func (s *Server) sqlConsolePage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	s.sqlPage(w, r, "Console", ui.SQLConsoleForm(s.consoleURL(conn), r.URL.Query().Get("sql")))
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
