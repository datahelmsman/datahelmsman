package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
)

// ErrPoolClosed reports a use of the pool after Close.
var ErrPoolClosed = errors.New("the server is shutting down")

type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// gateFor returns the mutex that serialises opening one connection. The
// caller holds p.mu.
func (p *Pool) gateFor(id string) *sync.Mutex {
	if p.gates == nil {
		p.gates = make(map[string]*sync.Mutex)
	}
	gate, ok := p.gates[id]
	if !ok {
		gate = &sync.Mutex{}
		p.gates[id] = gate
	}
	return gate
}

// tunnelFor returns the tunnel created for a connection by dialer.
func (p *Pool) tunnelFor(id string) *tunnel.Tunnel {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tunnels[id]
}

// openCached returns the cached client of a connection or connects one. The
// network connect runs without p.mu, so a server that does not answer holds
// up only requests for that connection, never the whole pool. Opening one
// connection is serialised, so concurrent requests share the result.
func openCached[T any](ctx context.Context, p *Pool, id string, cache map[string]T,
	check func(config.Connection) error,
	connect func(context.Context, config.Connection, dialFunc) (T, error),
	closer func(T)) (T, error) {
	var zero T
	p.mu.Lock()
	if v, ok := cache[id]; ok {
		p.mu.Unlock()
		return v, nil
	}
	if p.closed {
		p.mu.Unlock()
		return zero, ErrPoolClosed
	}
	index := slices.IndexFunc(p.connections, func(c config.Connection) bool { return c.ID == id })
	if index < 0 {
		p.mu.Unlock()
		return zero, fmt.Errorf("%w: %q", ErrUnknownConnection, id)
	}
	c := p.connections[index]
	if err := check(c); err != nil {
		p.mu.Unlock()
		return zero, err
	}
	dial := p.dialer(c)
	gate := p.gateFor(id)
	p.mu.Unlock()

	gate.Lock()
	defer gate.Unlock()
	p.mu.Lock()
	if v, ok := cache[id]; ok {
		p.mu.Unlock()
		return v, nil
	}
	p.mu.Unlock()

	v, err := connect(ctx, c, dial)
	if err != nil {
		return zero, fmt.Errorf("connection %q: %w", c.Name, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := slices.IndexFunc(p.connections, func(o config.Connection) bool { return o.ID == id })
	if p.closed || now < 0 || p.connections[now].URI != c.URI || p.connections[now].SSH != c.SSH {
		// Closed or edited while connecting: do not keep a stale client.
		closer(v)
		if p.closed {
			return zero, ErrPoolClosed
		}
		return zero, fmt.Errorf("connection %q changed while connecting, try again", c.Name)
	}
	cache[id] = v
	return v, nil
}
