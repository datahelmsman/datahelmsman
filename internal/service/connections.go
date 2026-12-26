package service

import (
	"context"
	"encoding/json"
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
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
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
		connection := config.Connection{
			ID: record.ID, Owner: record.Owner, Kind: record.Kind, Name: record.Name, URI: uri, ReadOnly: record.ReadOnly, Shared: record.Shared, Agent: record.Agent,
		}
		if record.SSH != "" {
			ssh, err := openTunnelConfig(box, record.SSH, record.ID)
			if err != nil {
				slog.Error("skip saved connection", "id", record.ID, "name", record.Name, "error", err)
				continue
			}
			connection.SSH = ssh
		}
		p.connections = append(p.connections, connection)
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
	if err := p.checkLocal(c); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	warnUnverifiedTLS(c)
	if err := p.checkTarget(context.Background(), c); err != nil {
		return err
	}
	if c.SSH != nil && c.SSH.HostKey == "" {
		fingerprint, err := probeHostKey(*c.SSH)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrBadConnection, err)
		}
		c.SSH.HostKey = fingerprint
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
	return p.UpdateConnectionTunnel(pr, id, uri, readOnly, shared, nil)
}

// TunnelChange describes the SSH tunnel part of an edit. Empty secrets keep
// the stored ones (the form never shows them), and an empty host key is
// looked up again when the server address changed.
type TunnelChange struct {
	// Enabled false removes the tunnel.
	Enabled bool
	Config  tunnel.Config
}

// UpdateConnectionTunnel is UpdateConnection that can also change the SSH
// tunnel; a nil change leaves it as it is.
func (p *Pool) UpdateConnectionTunnel(pr Principal, id, uri string, readOnly, shared bool, change *TunnelChange) error {
	var next config.Connection
	if change != nil && change.Enabled {
		// Only the owner may make the server contact a new SSH host, and the
		// host must be allowed, before anything touches the network.
		current := p.connection(id)
		switch {
		case current.ID == "" || !usable(pr, current):
			return fmt.Errorf("%w: %q", ErrUnknownConnection, id)
		case current.Owner == "":
			return fmt.Errorf("%w: %q", ErrConnectionFixed, current.Name)
		case current.Owner != pr.ID:
			return ErrNotAllowed
		}
		if err := p.checkTarget(context.Background(), config.Connection{SSH: &change.Config}); err != nil {
			return err
		}
		// Looking up the host key talks to the network, so it happens before
		// the lock is taken.
		merged, err := p.mergeTunnel(pr, id, change.Config)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrBadConnection, err)
		}
		next.SSH = &merged
	}
	// The new address must be allowed too; looked up before the lock is taken.
	if current := p.connection(id); current.ID != "" && usable(pr, current) && current.Owner == pr.ID {
		target := current
		if uri != "" {
			target.URI = uri
		}
		if next.SSH != nil {
			target.SSH = next.SSH
		}
		if uri != "" {
			if err := p.checkLocal(target); err != nil {
				return fmt.Errorf("%w: %w", ErrBadConnection, err)
			}
		}
		if err := p.checkTarget(context.Background(), target); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	index := slices.IndexFunc(p.connections, func(c config.Connection) bool { return c.ID == id })
	if index < 0 || !usable(pr, p.connections[index]) {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, id)
	}
	tunnelled := next.SSH
	next = p.connections[index]
	if change != nil {
		next.SSH = tunnelled
	}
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

// SetAgentAccess sets what agents may do with one of the principal's own
// connections. It applies to the agents of everyone who may use it.
func (p *Pool) SetAgentAccess(pr Principal, id, level string) error {
	if level != config.AgentNone && level != config.AgentRead && level != config.AgentWrite {
		return fmt.Errorf("%w: unknown agent access level %q", ErrBadConnection, level)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	index := slices.IndexFunc(p.connections, func(c config.Connection) bool { return c.ID == id })
	if index < 0 || !usable(pr, p.connections[index]) {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, id)
	}
	next := p.connections[index]
	switch {
	case next.Owner == "":
		return fmt.Errorf("%w: %q", ErrConnectionFixed, next.Name)
	case next.Owner != pr.ID:
		return ErrNotAllowed
	}
	next.Agent = level
	if err := p.persist(next); err != nil {
		return err
	}
	p.connections[index] = next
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

// RemoveConnectionsOf deletes every connection a removed user owned, from
// the store and from memory, so nothing of theirs stays shared or orphaned.
func (p *Pool) RemoveConnectionsOf(owner string) error {
	if owner == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var firstErr error
	kept := p.connections[:0]
	for _, c := range p.connections {
		if c.Owner != owner {
			kept = append(kept, c)
			continue
		}
		if p.store != nil {
			if err := p.store.DeleteConnection(c.ID); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("delete connection: %w", err)
			}
		}
		p.dropClient(c.ID)
	}
	p.connections = kept
	return firstErr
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
	sealedSSH := ""
	if c.SSH != nil {
		if sealedSSH, err = sealTunnelConfig(p.box, *c.SSH, c.ID); err != nil {
			return err
		}
	}
	return p.store.PutConnection(store.Connection{
		ID: c.ID, Owner: c.Owner, Kind: c.Kind, Name: c.Name, URI: sealed, ReadOnly: c.ReadOnly, Shared: c.Shared, Agent: c.Agent, SSH: sealedSSH, CreatedAt: time.Now().UTC(),
	})
}

// dropClientNow is dropClient for a SQL handle that must be closed before
// the caller goes on (a SQLite file about to be deleted). The caller holds p.mu.
func (p *Pool) dropClientNow(id string) {
	if db, ok := p.sqlDBs[id]; ok {
		delete(p.sqlDBs, id)
		_ = db.Close()
	}
	p.dropClient(id)
}

// dropClient forgets the cached client so the next use reconnects with the
// current settings. The caller holds p.mu.
func (p *Pool) dropClient(id string) {
	if c, ok := p.cbs[id]; ok {
		delete(p.cbs, id)
		go c.Close()
	}
	if c, ok := p.cqls[id]; ok {
		delete(p.cqls, id)
		go c.Close()
	}
	if c, ok := p.kvs[id]; ok {
		delete(p.kvs, id)
		go func() { _ = c.Close() }()
	}
	if fs, ok := p.storages[id]; ok {
		delete(p.storages, id)
		go func() { _ = fs.Close() }()
	}
	if t, ok := p.tunnels[id]; ok {
		delete(p.tunnels, id)
		defer func() { _ = t.Close() }() // after the clients, which use it, are released
	}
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
			slog.Warn("skip entry in the legacy connections file, the name is taken", "name", c.Name)
			continue
		}
		// The file never carried access for agents; that is only ever granted
		// in the application.
		c.ID, c.Owner, c.Shared, c.Agent = store.NewConnectionID(), owner, true, config.AgentNone
		if err := c.ValidateFor(p.sqliteDir == sqldb.AnyDir); err != nil {
			slog.Warn("skip invalid entry in the legacy connections file", "name", c.Name, "error", err)
			continue
		}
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
	// The file may hold passwords; keep the leftover private.
	_ = os.Chmod(path+".migrated", 0o600)
	return imported, nil
}

// probeHostKey asks the SSH server for its key so the fingerprint can be
// pinned when the connection is saved. A variable so tests can run offline.
var probeHostKey = func(c tunnel.Config) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return tunnel.Probe(ctx, c)
}

// mergeTunnel completes an edited tunnel configuration with what is stored:
// secrets the form left empty and the pinned host key while the address is
// unchanged.
func (p *Pool) mergeTunnel(pr Principal, id string, in tunnel.Config) (tunnel.Config, error) {
	old := p.connection(id)
	if old.ID != "" && old.Owner == pr.ID && old.SSH != nil {
		stored := *old.SSH
		if in.Auth == stored.Auth {
			if in.Password == "" {
				in.Password = stored.Password
			}
			if in.PrivateKey == "" {
				in.PrivateKey, in.Passphrase = stored.PrivateKey, stored.Passphrase
			}
		}
		if in.HostKey == "" && in.Host == stored.Host && in.Port == stored.Port {
			in.HostKey = stored.HostKey
		}
	}
	if err := in.Validate(); err != nil {
		return in, err
	}
	if in.HostKey == "" {
		fingerprint, err := probeHostKey(in)
		if err != nil {
			return in, err
		}
		in.HostKey = fingerprint
	}
	return in, nil
}

func sealTunnelConfig(box *secret.Box, c tunnel.Config, id string) (string, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode ssh settings: %w", err)
	}
	return box.Seal(string(data), id+"/ssh")
}

func openTunnelConfig(box *secret.Box, sealed, id string) (*tunnel.Config, error) {
	plain, err := box.Open(sealed, id+"/ssh")
	if err != nil {
		return nil, fmt.Errorf("ssh settings: %w", err)
	}
	var c tunnel.Config
	if err := json.Unmarshal([]byte(plain), &c); err != nil {
		return nil, fmt.Errorf("ssh settings: %w", err)
	}
	return &c, nil
}

// warnUnverifiedTLS logs when a saved connection turns certificate checks off
// (skip_verify=true, secure=false on S3), so the choice shows in the log.
func warnUnverifiedTLS(c config.Connection) {
	if strings.Contains(c.URI, "skip_verify=true") || strings.Contains(c.URI, "secure=false") {
		slog.Warn("connection does not verify the server certificate or uses no TLS", "name", c.Name, "kind", c.Kind)
	}
}
