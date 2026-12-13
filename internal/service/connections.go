package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/datahelmsman/datahelmsman/internal/config"
)

var (
	// ErrBadConnection reports connection settings that fail validation.
	ErrBadConnection = errors.New("invalid connection")
	// ErrConnectionFixed reports a connection that comes from the environment
	// and so cannot be changed in the UI.
	ErrConnectionFixed = errors.New("connection is configured by the environment")
	// ErrNoStore reports that connections cannot be saved.
	ErrNoStore = errors.New("saving connections is not configured")
)

// UseStore makes connection changes persistent. Connections named in fixed
// (those from the environment) are never written to the store or changed.
func (p *Pool) UseStore(store *config.Store, fixed ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.store = store
	p.fixed = fixed
}

// IsFixed reports whether a connection comes from the environment.
func (p *Pool) IsFixed(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.fixed, name)
}

// AddConnection saves a new connection.
func (p *Pool) AddConnection(connection config.Connection) error {
	if err := connection.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.ContainsFunc(p.connections, func(c config.Connection) bool { return c.Name == connection.Name }) {
		return fmt.Errorf("%w: connection %q", ErrAlreadyExists, connection.Name)
	}
	return p.commit(append(slices.Clone(p.connections), connection))
}

// UpdateConnection changes a saved connection. An empty uri keeps the stored
// one, so the form never has to show the secret.
func (p *Pool) UpdateConnection(name, uri string, readOnly bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Contains(p.fixed, name) {
		return fmt.Errorf("%w: %q", ErrConnectionFixed, name)
	}
	next := slices.Clone(p.connections)
	index := slices.IndexFunc(next, func(c config.Connection) bool { return c.Name == name })
	if index < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, name)
	}
	if uri != "" {
		next[index].URI = uri
	}
	next[index].ReadOnly = readOnly
	if err := next[index].Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if err := p.commit(next); err != nil {
		return err
	}
	p.dropClient(name)
	return nil
}

// RemoveConnection deletes a saved connection and closes its client.
func (p *Pool) RemoveConnection(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Contains(p.fixed, name) {
		return fmt.Errorf("%w: %q", ErrConnectionFixed, name)
	}
	next := slices.DeleteFunc(slices.Clone(p.connections), func(c config.Connection) bool { return c.Name == name })
	if len(next) == len(p.connections) {
		return fmt.Errorf("%w: %q", ErrUnknownConnection, name)
	}
	if err := p.commit(next); err != nil {
		return err
	}
	p.dropClient(name)
	return nil
}

// commit persists next (without fixed connections) and makes it current.
// The caller holds p.mu.
func (p *Pool) commit(next []config.Connection) error {
	if p.store == nil {
		return ErrNoStore
	}
	saved := make([]config.Connection, 0, len(next))
	for _, connection := range next {
		if !slices.Contains(p.fixed, connection.Name) {
			saved = append(saved, connection)
		}
	}
	if err := p.store.Save(saved); err != nil {
		return fmt.Errorf("save connections: %w", err)
	}
	p.connections = next
	return nil
}

// dropClient forgets the cached client so the next use reconnects with the
// current settings. The caller holds p.mu.
func (p *Pool) dropClient(name string) {
	client, ok := p.clients[name]
	if !ok {
		return
	}
	delete(p.clients, name)
	go func() { _ = client.Close(context.Background()) }()
}
