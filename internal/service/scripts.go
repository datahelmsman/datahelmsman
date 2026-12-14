package service

import (
	"errors"

	"github.com/datahelmsman/datahelmsman/internal/store"
)

// ErrNoScriptStore reports that this instance keeps no per-user data (it runs
// without an account database).
var ErrNoScriptStore = errors.New("saved scripts are not available")

// ScriptView is a console script for display.
type ScriptView = store.Script

// scriptOwner is the key of a user's scripts; a instance without accounts has a
// single anonymous user.
func scriptOwner(pr Principal) string {
	if pr.ID == "" {
		return "local"
	}
	return pr.ID
}

// ScriptsAvailable tells whether history and saved scripts can be kept.
func (p *Pool) ScriptsAvailable() bool { return p.store != nil }

// RecordConsoleRun remembers a script the user ran. Failures are not worth
// failing the run for, so callers may ignore the error.
func (p *Pool) RecordConsoleRun(pr Principal, conn, sql string) error {
	if p.store == nil {
		return ErrNoScriptStore
	}
	return p.store.AddHistory(scriptOwner(pr), conn, sql)
}

// ConsoleHistory lists the user's recent runs on a connection, newest first.
func (p *Pool) ConsoleHistory(pr Principal, conn string) ([]ScriptView, error) {
	if p.store == nil {
		return nil, nil
	}
	return p.store.History(scriptOwner(pr), conn)
}

// ClearConsoleHistory forgets the user's runs on a connection.
func (p *Pool) ClearConsoleHistory(pr Principal, conn string) error {
	if p.store == nil {
		return ErrNoScriptStore
	}
	return p.store.ClearHistory(scriptOwner(pr), conn)
}

// ConsoleScripts lists the user's saved scripts on a connection.
func (p *Pool) ConsoleScripts(pr Principal, conn string) ([]ScriptView, error) {
	if p.store == nil {
		return nil, nil
	}
	return p.store.Scripts(scriptOwner(pr), conn)
}

// SaveConsoleScript saves (or, by name, replaces) a named script.
func (p *Pool) SaveConsoleScript(pr Principal, conn, name, sql string) (ScriptView, error) {
	if p.store == nil {
		return ScriptView{}, ErrNoScriptStore
	}
	return p.store.SaveScript(scriptOwner(pr), conn, name, sql)
}

// ConsoleScript loads a saved script or history entry of the user.
func (p *Pool) ConsoleScript(pr Principal, conn, id string) (ScriptView, error) {
	if p.store == nil {
		return ScriptView{}, ErrNoScriptStore
	}
	return p.store.Script(scriptOwner(pr), conn, id)
}

// DeleteConsoleScript removes a saved script.
func (p *Pool) DeleteConsoleScript(pr Principal, conn, id string) error {
	if p.store == nil {
		return ErrNoScriptStore
	}
	return p.store.DeleteScript(scriptOwner(pr), conn, id)
}
