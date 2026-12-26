package service

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/safeurl"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// CreateSQLiteDatabase creates a new, empty SQLite file inside the SQLite
// directory and saves a connection to it.
func (p *Pool) CreateSQLiteDatabase(pr Principal, c config.Connection) error {
	if p.noWrites.Load() {
		return ErrReadOnlyConnection
	}
	c.Kind = config.KindSQLite
	if err := c.ValidateFor(p.anySQLitePath()); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	p.mu.Lock()
	dir := p.sqliteDir
	p.mu.Unlock()
	if dir == "" {
		return fmt.Errorf("%w: %w", ErrBadConnection, sqldb.ErrSQLiteDisabled)
	}
	if err := sqldb.CreateSQLiteFile(dir, c.URI); err != nil {
		if errors.Is(err, sqldb.ErrExists) {
			return fmt.Errorf("%w: %w", ErrAlreadyExists, err)
		}
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if err := p.AddConnection(pr, c); err != nil {
		_ = sqldb.DeleteSQLiteFile(dir, c.URI) // do not leave an orphan behind
		return err
	}
	return nil
}

// DeleteSQLiteDatabase removes a SQLite file and its connection. Only the
// owner and admins may, never for read-only connections, and not while
// another connection points at the same file.
func (p *Pool) DeleteSQLiteDatabase(pr Principal, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := slices.IndexFunc(p.connections, func(c config.Connection) bool { return c.ID == id })
	if index < 0 || (!usable(pr, p.connections[index]) && !pr.Admin) {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, id)
	}
	c := p.connections[index]
	switch {
	case c.Kind != config.KindSQLite:
		return fmt.Errorf("%w: only SQLite databases are files", ErrBadConnection)
	case c.Owner == "":
		return fmt.Errorf("%w: %q", ErrConnectionFixed, c.Name)
	case c.Owner != pr.ID && !pr.Admin:
		return ErrNotAllowed
	case p.noDeletes.Load():
		return ErrNoDelete
	case c.ReadOnly || p.noWrites.Load():
		return fmt.Errorf("%w: %q", ErrReadOnlyConnection, c.Name)
	case p.sqliteDir == "":
		return sqldb.ErrSQLiteDisabled
	case p.store == nil:
		return ErrNoStore
	}
	for _, other := range p.connections {
		if other.ID != id && other.Kind == config.KindSQLite && other.URI == c.URI {
			return fmt.Errorf("%w: connection %q uses the same file", ErrAlreadyExists, other.Name)
		}
	}
	p.dropClientNow(id) // close the handle first so the file is not in use
	if err := sqldb.DeleteSQLiteFile(p.sqliteDir, c.URI); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := p.store.DeleteConnection(id); err != nil {
		return fmt.Errorf("delete connection: %w", err)
	}
	p.connections = slices.Delete(p.connections, index, index+1)
	return nil
}

// AddDerivedConnection saves a new connection to another database on the
// same server as an existing PostgreSQL connection, with the same
// credentials and read-only setting.
func (p *Pool) AddDerivedConnection(pr Principal, sourceID, database string) error {
	source := p.connection(sourceID)
	if source.ID == "" || !usable(pr, source) {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, sourceID)
	}
	if !sqldb.KindHasDatabases(source.Kind) {
		return fmt.Errorf("%w: %w", ErrBadConnection, sqldb.ErrUnsupported)
	}
	if err := sqldb.ValidName(database); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	parsed, err := safeurl.Parse(source.URI)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if source.Kind == config.KindMSSQL { // the database is a query option, the path names an instance
		query := parsed.Query()
		query.Set("database", database)
		parsed.RawQuery = query.Encode()
	} else {
		parsed.Path, parsed.RawPath = "/"+database, ""
	}
	return p.AddConnection(pr, config.Connection{
		Kind: source.Kind, Name: source.Name + " - " + database, URI: parsed.String(), ReadOnly: source.ReadOnly, SSH: source.SSH,
	})
}
