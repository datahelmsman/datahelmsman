package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"

	"github.com/datahelmsman/datahelmsman/internal/cb"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/cql"
	"github.com/datahelmsman/datahelmsman/internal/kv"
	"github.com/datahelmsman/datahelmsman/internal/mongo"
	"github.com/datahelmsman/datahelmsman/internal/netguard"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
)

// ErrUnknownConnection reports a connection name that is not configured.
var ErrUnknownConnection = errors.New("unknown connection")

// ErrWrongKind reports an operation on a connection of another engine kind,
// for example a document view of a PostgreSQL connection.
var ErrWrongKind = errors.New("connection has a different kind")

// Pool lazily connects to the configured servers and reuses the clients.
type Pool struct {
	mu          sync.Mutex
	connections []config.Connection
	clients     map[string]*mongo.Client
	sqlDBs      map[string]*sqldb.DB
	tunnels     map[string]*tunnel.Tunnel
	storages    map[string]storage.FS
	kvs         map[string]*kv.Client
	cqls        map[string]*cql.Client
	cbs         map[string]*cb.Client
	guard       bool
	sqliteDir   string
	pageSize    int64
	store       *store.Store
	box         *secret.Box

	collectionLocks map[string]*sync.Mutex

	tasks      *tasks.Registry
	background context.Context
	cancel     context.CancelFunc
	workers    sync.WaitGroup
}

// NewPool returns a pool for the given connections.
func NewPool(connections []config.Connection, pageSize int64) *Pool {
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	background, cancel := context.WithCancel(context.Background())
	connections = slices.Clone(connections)
	for index := range connections {
		if connections[index].ID == "" {
			connections[index].ID = connections[index].Name
		}
	}
	return &Pool{
		connections: connections,
		clients:     make(map[string]*mongo.Client),
		sqlDBs:      make(map[string]*sqldb.DB),
		tunnels:     make(map[string]*tunnel.Tunnel),
		storages:    make(map[string]storage.FS),
		kvs:         make(map[string]*kv.Client),
		cqls:        make(map[string]*cql.Client),
		cbs:         make(map[string]*cb.Client),
		pageSize:    pageSize,
		tasks:       tasks.NewRegistry(nil),
		background:  background,
		cancel:      cancel,
	}
}

// connection returns the configured connection with that id, or the zero
// value when unknown (client then reports ErrUnknownConnection).
func (p *Pool) connection(id string) config.Connection {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, connection := range p.connections {
		if connection.ID == id {
			return connection
		}
	}
	return config.Connection{}
}

// sameServer reports whether two connection names address the same server URI.
func (p *Pool) sameServer(a, b string) bool {
	return a == b || (p.connection(a).URI != "" && p.connection(a).URI == p.connection(b).URI)
}

// PageSize is the number of documents shown per page.
func (p *Pool) PageSize() int64 { return p.pageSize }

// snapshot returns every configured connection regardless of who may use it.
func (p *Pool) snapshot() []config.Connection {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]config.Connection(nil), p.connections...)
}

// SetSQLiteDir enables SQLite connections inside dir.
func (p *Pool) SetSQLiteDir(dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sqliteDir = dir
}

// SetNetworkGuard makes the pool refuse connections to loopback, private and
// link-local addresses, for servers whose users are not the operator.
func (p *Pool) SetNetworkGuard(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.guard = on
}

// checkTarget fails when the guard is on and the connection points at a
// blocked address. The dial-time check (netguard.DialContext) is the one that
// cannot be tricked; this one gives the user an error when saving.
func (p *Pool) checkTarget(ctx context.Context, c config.Connection) error {
	p.mu.Lock()
	on := p.guard
	p.mu.Unlock()
	if !on {
		return nil
	}
	for _, host := range c.Hosts() {
		if err := netguard.CheckHost(ctx, host); err != nil {
			return fmt.Errorf("%w: %w", ErrBadConnection, err)
		}
	}
	return nil
}

// anySQLitePath reports whether SQLite files may be anywhere (desktop edition).
func (p *Pool) anySQLitePath() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sqliteDir == sqldb.AnyDir
}

// Ping connects to the named server if needed and verifies it responds.
func (p *Pool) Ping(ctx context.Context, name string) error {
	if config.IsStorage(p.connection(name).Kind) {
		_, err := p.storageFS(ctx, name)
		return err
	}
	if config.IsCB(p.connection(name).Kind) {
		_, err := p.cbClient(ctx, name)
		return err
	}
	if config.IsCQL(p.connection(name).Kind) {
		c, err := p.cqlClient(ctx, name)
		if err != nil {
			return err
		}
		return c.Ping(ctx)
	}
	if config.IsKV(p.connection(name).Kind) {
		c, err := p.kvClient(ctx, name)
		if err != nil {
			return err
		}
		return c.Ping(ctx)
	}
	if config.IsSQL(p.connection(name).Kind) {
		db, err := p.sqlDB(ctx, name)
		if err != nil {
			return err
		}
		return db.Ping(ctx)
	}
	_, err := p.client(ctx, name)
	return err
}

// ConnectionKind returns the engine kind of a connection ("" if unknown).
func (p *Pool) ConnectionKind(id string) string {
	c := p.connection(id)
	if c.ID == "" {
		return ""
	}
	return c.EffectiveKind()
}

// sqlDB returns the open SQL connection, opening it on first use.
func (p *Pool) sqlDB(ctx context.Context, id string) (*sqldb.DB, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if db, ok := p.sqlDBs[id]; ok {
		return db, nil
	}
	for _, connection := range p.connections {
		if connection.ID != id {
			continue
		}
		if !config.IsSQL(connection.Kind) {
			return nil, fmt.Errorf("%w: %q is not a SQL connection", ErrWrongKind, connection.Name)
		}
		if p.guard && connection.Owner != "" && (connection.Kind == config.KindExasol || connection.Kind == config.KindLibSQL) {
			// These drivers cannot take a guarded dialer, so check the address here.
			for _, host := range connection.Hosts() {
				if err := netguard.CheckHost(ctx, host); err != nil {
					return nil, fmt.Errorf("connection %q: %w", connection.Name, err)
				}
			}
		}
		db, err := sqldb.Open(ctx, connection.Kind, connection.URI, sqldb.Options{
			ReadOnly: connection.ReadOnly, SQLiteDir: p.sqliteDir, Dial: p.dialer(connection),
		})
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", connection.Name, err)
		}
		p.sqlDBs[id] = db
		return db, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownConnection, id)
}

func (p *Pool) client(ctx context.Context, name string) (*mongo.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if client, ok := p.clients[name]; ok {
		return client, nil
	}
	for _, connection := range p.connections {
		if connection.ID != name {
			continue
		}
		if config.IsSQL(connection.Kind) || config.IsStorage(connection.Kind) || config.IsKV(connection.Kind) || config.IsCQL(connection.Kind) || config.IsCB(connection.Kind) {
			return nil, fmt.Errorf("%w: %q is not a MongoDB connection", ErrWrongKind, connection.Name)
		}
		client, err := mongo.ConnectVia(ctx, connection.URI, p.dialer(connection))
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", connection.Name, err)
		}
		p.clients[name] = client
		return client, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownConnection, name)
}

// dialer returns the dial function of the connection's SSH tunnel, creating
// the tunnel on first use; nil when the connection has none. The caller holds
// p.mu.
func (p *Pool) dialer(c config.Connection) func(context.Context, string, string) (net.Conn, error) {
	if c.SSH == nil {
		// Connections set by the operator (DATACRAFT_URI, Owner "") are trusted.
		if p.guard && c.Owner != "" {
			return netguard.DialContext
		}
		return nil
	}
	t, ok := p.tunnels[c.ID]
	if !ok {
		t = tunnel.New(*c.SSH)
		p.tunnels[c.ID] = t
	}
	return t.Dial
}

// Close disconnects every open client.
func (p *Pool) Close(ctx context.Context) error {
	p.cancel() // abort running tasks and wait for them before disconnecting
	p.workers.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	var errs []error
	for name, client := range p.clients {
		if err := client.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("close %q: %w", name, err))
		}
		delete(p.clients, name)
	}
	for id, db := range p.sqlDBs {
		if err := db.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close %q: %w", id, err))
		}
		delete(p.sqlDBs, id)
	}
	for id, fs := range p.storages {
		_ = fs.Close()
		delete(p.storages, id)
	}
	for id, c := range p.kvs {
		_ = c.Close()
		delete(p.kvs, id)
	}
	for id, c := range p.cqls {
		c.Close()
		delete(p.cqls, id)
	}
	for id, c := range p.cbs {
		c.Close()
		delete(p.cbs, id)
	}
	for id, t := range p.tunnels {
		_ = t.Close()
		delete(p.tunnels, id)
	}
	return errors.Join(errs...)
}

// ErrUnhealthy reports that no configured server is reachable.
var ErrUnhealthy = errors.New("no MongoDB connection")

// Healthy reports nil when at least one configured server answers. With no
// connections configured there is nothing to check, so the pool is healthy.
func (p *Pool) Healthy(ctx context.Context) error {
	connections := p.snapshot()
	if len(connections) == 0 {
		return nil
	}
	for _, connection := range connections {
		if err := p.Ping(ctx, connection.ID); err == nil {
			return nil
		}
	}
	return ErrUnhealthy
}
