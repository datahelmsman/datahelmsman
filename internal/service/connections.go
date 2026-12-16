package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

var (
	// ErrBadConnection reports connection settings that fail validation.
	ErrBadConnection = errors.New("invalid connection")
	// ErrConnectionFixed reports a connection that comes from the environment
	// and so cannot be changed in the UI.
	ErrConnectionFixed = errors.New("connection is configured by the environment")
	// ErrNoStore reports that connections cannot be saved.
	ErrNoStore = errors.New("saving connections is not configured")
	// ErrNotAllowed reports a change the user has no right to make.
	ErrNotAllowed = errors.New("you may not change this connection")
)

// Principal is the user on whose behalf a request runs.
type Principal struct {
	ID    string
	Admin bool
}

// ConnectionView is a connection as one user sees it. The URI is inside
// Connection but must only be shown redacted.
type ConnectionView struct {
	config.Connection
	// OwnerEmail is empty for the environment connection.
	OwnerEmail string
	// Fixed connections come from the environment.
	Fixed bool
	// Mine is true for connections the user owns.
	Mine bool
	// CanEdit is true for the owner; CanDelete also for admins.
	CanEdit, CanDelete bool
}

// usable reports whether the principal may work with c: own connections,
// shared ones and the environment connection. Admins get no extra access to
// other users' private connections.
func usable(pr Principal, c config.Connection) bool {
	return c.Owner == "" || c.Shared || c.Owner == pr.ID
}

// UseStore loads the saved connections from the store and makes later changes
// persistent. URIs are sealed with box.
func (p *Pool) UseStore(db *store.Store, box *secret.Box) error {
	saved, err := db.Connections()
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.store, p.box = db, box
	for _, record := range saved {
		uri, err := box.Open(record.URI, record.ID)
		if err != nil {
			// One unreadable record (for example after a key change) must
			// not take the whole service down.
			slog.Error("skip saved connection", "id", record.ID, "name", record.Name, "error", err)
			continue
		}
		p.connections = append(p.connections, config.Connection{
			ID: record.ID, Owner: record.Owner, Kind: record.Kind, Name: record.Name, URI: uri, ReadOnly: record.ReadOnly, Shared: record.Shared,
		})
	}
	return nil
}

func (p *Pool) view(c config.Connection, pr Principal) ConnectionView {
	v := ConnectionView{Connection: c, Fixed: c.Owner == "", Mine: c.Owner == pr.ID && c.Owner != ""}
	v.CanEdit = v.Mine
	v.CanDelete = !v.Fixed && (v.Mine || pr.Admin)
	if c.Owner != "" && p.store != nil {
		if user, err := p.store.User(c.Owner); err == nil {
			v.OwnerEmail = user.Email
		}
	}
	return v
}

// VisibleConnections lists the connections the principal may use, sorted by
// name.
func (p *Pool) VisibleConnections(pr Principal) []ConnectionView {
	p.mu.Lock()
	defer p.mu.Unlock()
	var views []ConnectionView
	for _, c := range p.connections {
		if usable(pr, c) {
			views = append(views, p.view(c, pr))
		}
	}
	slices.SortFunc(views, func(a, b ConnectionView) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return views
}

// AllConnections lists every connection for the admin overview. It is meant
// for managing (deleting), not for using them.
func (p *Pool) AllConnections(pr Principal) ([]ConnectionView, error) {
	if !pr.Admin {
		return nil, ErrNotAllowed
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	views := make([]ConnectionView, 0, len(p.connections))
	for _, c := range p.connections {
		views = append(views, p.view(c, pr))
	}
	return views, nil
}

// CanUse reports whether the principal may work with the connection.
func (p *Pool) CanUse(pr Principal, id string) bool {
	c := p.connection(id)
	return c.ID != "" && usable(pr, c)
}

// ConnectionName returns the display name of a connection ("" if unknown).
func (p *Pool) ConnectionName(id string) string { return p.connection(id).Name }

// IsFixed reports whether a connection comes from the environment.
func (p *Pool) IsFixed(id string) bool {
	c := p.connection(id)
	return c.ID != "" && c.Owner == ""
}

// AddConnection saves a new connection owned by the principal.
func (p *Pool) AddConnection(pr Principal, c config.Connection) error {
	c.Name = strings.TrimSpace(c.Name)
	c.Kind = c.EffectiveKind()
	if err := c.ValidateFor(p.anySQLitePath()); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if err := sqldb.ValidateTarget(c.Kind, c.URI); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c.Kind == config.KindSQLite && p.sqliteDir == "" {
		return fmt.Errorf("%w: %w", ErrBadConnection, sqldb.ErrSQLiteDisabled)
	}
	if slices.ContainsFunc(p.connections, func(o config.Connection) bool { return o.Owner == pr.ID && o.Name == c.Name }) {
		return fmt.Errorf("%w: you already have a connection named %q", ErrAlreadyExists, c.Name)
	}
	c.ID, c.Owner = store.NewConnectionID(), pr.ID
	if err := p.persist(c); err != nil {
		return err
	}
	p.connections = append(p.connections, c)
	return nil
}

// UpdateConnection changes one of the principal's own connections. An empty
// uri keeps the stored one, so the form never has to show the secret.
func (p *Pool) UpdateConnection(pr Principal, id, uri string, readOnly, shared bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := slices.IndexFunc(p.connections, func(c config.Connection) bool { return c.ID == id })
	if index < 0 || !usable(pr, p.connections[index]) {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, id)
	}
	next := p.connections[index]
	if next.Owner == "" {
		return fmt.Errorf("%w: %q", ErrConnectionFixed, next.Name)
	}
	if next.Owner != pr.ID {
		return ErrNotAllowed
	}
	if uri != "" {
		next.URI = uri
	}
	next.ReadOnly, next.Shared = readOnly, shared
	// p.mu is held, so read the setting directly.
	if err := next.ValidateFor(p.sqliteDir == sqldb.AnyDir); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if err := sqldb.ValidateTarget(next.Kind, next.URI); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if err := p.persist(next); err != nil {
		return err
	}
	p.connections[index] = next
	p.dropClient(id)
	return nil
}

// RemoveConnection deletes a connection: its owner may, and so may an admin.
func (p *Pool) RemoveConnection(pr Principal, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := slices.IndexFunc(p.connections, func(c config.Connection) bool { return c.ID == id })
	if index < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, id)
	}
	c := p.connections[index]
	switch {
	case c.Owner == "":
		return fmt.Errorf("%w: %q", ErrConnectionFixed, c.Name)
	case c.Owner != pr.ID && !pr.Admin:
		if usable(pr, c) {
			return ErrNotAllowed
		}
		return fmt.Errorf("%w: %q", ErrUnknownConnection, id) // do not reveal private connections
	}
	if p.store == nil {
		return ErrNoStore
	}
	if err := p.store.DeleteConnection(id); err != nil {
		return fmt.Errorf("delete connection: %w", err)
	}
	p.connections = slices.Delete(p.connections, index, index+1)
	p.dropClient(id)
	return nil
}

// persist writes one connection to the store. The caller holds p.mu.
func (p *Pool) persist(c config.Connection) error {
	if p.store == nil || p.box == nil {
		return ErrNoStore
	}
	sealed, err := p.box.Seal(c.URI, c.ID)
	if err != nil {
		return err
	}
	return p.store.PutConnection(store.Connection{
		ID: c.ID, Owner: c.Owner, Kind: c.Kind, Name: c.Name, URI: sealed, ReadOnly: c.ReadOnly, Shared: c.Shared, CreatedAt: time.Now().UTC(),
	})
}

// dropClient forgets the cached client so the next use reconnects with the
// current settings. The caller holds p.mu.
func (p *Pool) dropClient(id string) {
	if db, ok := p.sqlDBs[id]; ok {
		delete(p.sqlDBs, id)
		go func() { _ = db.Close() }()
	}
	client, ok := p.clients[id]
	if !ok {
		return
	}
	delete(p.clients, id)
	go func() { _ = client.Close(context.Background()) }()
}

// ImportLegacy moves connections from the old connections.json into the store
// as shared connections owned by owner, then renames the file so it is only
// imported once. A missing file is not an error.
func (p *Pool) ImportLegacy(path, owner string) (int, error) {
	legacy, err := config.NewStoreAt(path).Load()
	if err != nil {
		return 0, err
	}
	if len(legacy) == 0 {
		return 0, nil
	}
	p.mu.Lock()
	imported := 0
	for _, c := range legacy {
		if slices.ContainsFunc(p.connections, func(o config.Connection) bool { return o.Owner == owner && o.Name == c.Name }) {
			continue
		}
		c.ID, c.Owner, c.Shared = store.NewConnectionID(), owner, true
		if err := p.persist(c); err != nil {
			p.mu.Unlock()
			return imported, err
		}
		p.connections = append(p.connections, c)
		imported++
	}
	p.mu.Unlock()
	if err := os.Rename(path, path+".migrated"); err != nil {
		return imported, fmt.Errorf("rename imported file: %w", err)
	}
	return imported, nil
}
