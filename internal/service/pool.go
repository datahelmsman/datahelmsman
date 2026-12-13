package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/mongo"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/store"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
)

// ErrUnknownConnection reports a connection name that is not configured.
var ErrUnknownConnection = errors.New("unknown connection")

// Pool lazily connects to the configured servers and reuses the clients.
type Pool struct {
	mu          sync.Mutex
	connections []config.Connection
	clients     map[string]*mongo.Client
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

// Ping connects to the named server if needed and verifies it responds.
func (p *Pool) Ping(ctx context.Context, name string) error {
	_, err := p.client(ctx, name)
	return err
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
		client, err := mongo.Connect(ctx, connection.URI)
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", connection.Name, err)
		}
		p.clients[name] = client
		return client, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownConnection, name)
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
