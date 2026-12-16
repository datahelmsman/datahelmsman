package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/chasefleming/elem-go"

	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

// connectionOptions are the connections the user may copy to.
func (s *Server) connectionOptions(r *http.Request) []ui.Link {
	views := s.backend.VisibleConnections(s.principal(r))
	options := make([]ui.Link, 0, len(views))
	for _, view := range views {
		options = append(options, ui.Link{Label: view.Name, URL: view.ID})
	}
	return options
}

func (s *Server) createDatabase(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	err := s.backend.CreateDatabase(r.Context(), conn, r.PostFormValue("database"), r.PostFormValue("collection"))
	s.finish(w, r, err, conn, "", "", s.connURL(conn), s.connURL(conn), "Database created!")
}

func (s *Server) dropDatabase(w http.ResponseWriter, r *http.Request) {
	conn, database := r.PathValue("conn"), r.PathValue("db")
	err := s.backend.DropDatabase(r.Context(), conn, database)
	s.finish(w, r, err, conn, database, "", s.connURL(conn), s.dbURL(conn, database), "Database deleted!")
}

func (s *Server) createCollection(w http.ResponseWriter, r *http.Request) {
	conn, database, name := r.PathValue("conn"), r.PathValue("db"), r.PostFormValue("collection")
	err := s.backend.CreateCollection(r.Context(), conn, database, name)
	s.finish(w, r, err, conn, database, name, s.collURL(conn, database, name), s.dbURL(conn, database), "Collection created!")
}

func (s *Server) renameCollection(w http.ResponseWriter, r *http.Request) {
	conn, database, from, to := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll"), r.PostFormValue("collection")
	err := s.backend.RenameCollection(r.Context(), conn, database, from, to)
	s.finish(w, r, err, conn, database, from, s.collURL(conn, database, to), s.collURL(conn, database, from), "Collection renamed!")
}

func (s *Server) dropCollection(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	err := s.backend.DropCollection(r.Context(), conn, database, collection)
	s.finish(w, r, err, conn, database, collection, s.dbURL(conn, database), s.collURL(conn, database, collection), fmt.Sprintf("Collection %q deleted!", collection))
}

func (s *Server) deleteMatching(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	deleted, err := s.backend.DeleteMatching(r.Context(), conn, database, collection, r.PostFormValue("query"))
	here := s.collURL(conn, database, collection)
	s.finish(w, r, err, conn, database, collection, here, here, fmt.Sprintf("%d documents deleted from %q", deleted, collection))
}

func (s *Server) createIndex(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	_, err := s.backend.CreateIndex(r.Context(), conn, database, collection, r.PostFormValue("index"))
	here := s.collURL(conn, database, collection)
	s.finish(w, r, err, conn, database, collection, here, here, "Index created!")
}

func (s *Server) dropIndex(w http.ResponseWriter, r *http.Request) {
	conn, database, collection := r.PathValue("conn"), r.PathValue("db"), r.PathValue("coll")
	err := s.backend.DropIndex(r.Context(), conn, database, collection, r.PathValue("name"))
	here := s.collURL(conn, database, collection)
	s.finish(w, r, err, conn, database, collection, here, here, "Index deleted!")
}

// startCopy starts a background copy and sends the user to the task list.
func (s *Server) startCopy(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	request := service.CopyRequest{
		SourceConn: conn,
		SourceDB:   r.PostFormValue("sourceDB"),
		Collection: r.PostFormValue("collection"),
		DestConn:   r.PostFormValue("destConn"),
		DestDB:     r.PostFormValue("destDB"),
		Overwrite:  r.PostFormValue("overwrite") == "on",
	}
	if s.opts.Accounts != nil && !s.backend.CanUse(s.principal(r), request.DestConn) {
		s.formError(w, r, http.StatusBadRequest, "Choose a target connection from the list.", s.dbURL(conn, request.SourceDB))
		return
	}
	request.Owner = s.principal(r).ID
	_, err := s.backend.StartCopy(r.Context(), request)
	s.finish(w, r, err, conn, request.SourceDB, request.Collection, s.url("tasks"), s.dbURL(conn, request.SourceDB), "Copy started.")
}

func taskRows(base string, list []tasks.Task) []ui.TaskRow {
	rows := make([]ui.TaskRow, 0, len(list))
	for _, task := range list {
		rows = append(rows, ui.TaskRow{
			ID: task.ID, Description: task.Description, Detail: task.Detail, State: task.State.String(),
			Copied: task.Copied, Total: task.Total, Err: task.Err, Started: task.StartedAt,
			CancelURL: base + "tasks/" + strconv.Itoa(task.ID) + "/cancel",
		})
	}
	return rows
}

func (s *Server) tasksFragment(r *http.Request) elem.Node {
	return ui.Tasks(taskRows(s.opts.BaseURL, s.backend.Tasks(s.principal(r))), s.url("tasks/list"))
}

func (s *Server) tasksPage(w http.ResponseWriter, r *http.Request) {
	content := elem.Div(nil,
		ui.PlainBreadcrumbs(ui.Link{Label: "Connections", URL: s.url("/")}),
		elem.H1(nil, elem.Text("Background tasks")),
		s.tasksFragment(r),
	)
	s.page(w, r, http.StatusOK, "Tasks", content)
}

func (s *Server) tasksList(w http.ResponseWriter, r *http.Request) {
	render(w, http.StatusOK, s.tasksFragment(r).Render())
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	s.backend.CancelTask(s.principal(r), id)
	render(w, http.StatusOK, s.tasksFragment(r).Render())
}

// databaseControls are the forms shown below a connection's database list.
func (s *Server) databaseControls(conn string) []elem.Node {
	if s.opts.ReadOnly {
		return nil
	}
	return []elem.Node{
		elem.H3(nil, elem.Text("New database")),
		ui.ErrorSlot(),
		ui.CreateDatabaseForm(s.connURL(conn)),
	}
}

// collectionControls are the forms shown below a database's collection list.
func (s *Server) collectionControls(r *http.Request, conn, database string) []elem.Node {
	if s.opts.ReadOnly {
		return nil
	}
	controls := []elem.Node{
		elem.H3(nil, elem.Text("Manage database")),
		ui.ErrorSlot(),
		ui.CreateCollectionForm(s.dbURL(conn, database)),
		ui.CopyForm(s.connURL(conn)+"copy", database, "", s.connectionOptions(r), conn),
	}
	if !s.opts.NoDelete {
		controls = append(controls, ui.DropButton(s.dbURL(conn, database), "Delete database", "Delete database "+database+" and everything in it?"))
	}
	return controls
}

// manageCollection builds the management panel of the collection view.
func (s *Server) manageCollection(r *http.Request, conn, database, collection string) elem.Node {
	if s.opts.ReadOnly {
		return nil
	}
	here := s.collURL(conn, database, collection)
	controls := []elem.Node{
		ui.RenameForm(here, collection),
		ui.CopyForm(s.connURL(conn)+"copy", database, collection, s.connectionOptions(r), conn),
		ui.ImportForm(here+"/import", s.storageChoices(r, false)),
	}
	if !s.opts.NoDelete {
		controls = append(controls,
			ui.DeleteMatchingForm(here+"/delete-matching"),
			ui.DropButton(here, "Drop collection", "Drop collection "+collection+" with all its documents?"),
		)
	}
	if infos, err := s.backend.Indexes(r.Context(), conn, database, collection); err == nil {
		rows := make([]ui.IndexRow, 0, len(infos))
		for _, info := range infos {
			row := ui.IndexRow{Name: info.Name, Keys: info.Keys, Unique: info.Unique, Size: info.Size}
			if info.Name != "_id_" && !s.opts.NoDelete {
				row.DropAction = here + "/indexes/" + url.PathEscape(info.Name)
			}
			rows = append(rows, row)
		}
		controls = append(controls, ui.Indexes(rows, here+"/indexes"))
	}
	return ui.ManagePanel(controls...)
}
