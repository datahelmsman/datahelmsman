package service

import (
	"errors"
	"fmt"
)

// ErrNoDelete reports a removal while the application runs in no-delete mode.
var ErrNoDelete = errors.New("delete operations are not permitted")

// SetLimits turns on the application-wide read-only and no-delete modes. They
// are enforced here, so that every caller of the pool is bound by them, and
// come on top of the read-only flag of a single connection.
func (p *Pool) SetLimits(readOnly, noDelete bool) {
	p.noWrites.Store(readOnly)
	p.noDeletes.Store(noDelete)
	// SQL handles fix their read-only mode when they are opened.
	p.mu.Lock()
	defer p.mu.Unlock()
	for id := range p.sqlDBs {
		p.dropClient(id)
	}
}

// readOnly reports whether writes to the connection are refused.
func (p *Pool) readOnly(id string) bool {
	return p.noWrites.Load() || p.connection(id).ReadOnly
}

// mayWrite fails when the connection must not be changed.
func (p *Pool) mayWrite(id string) error {
	if !p.readOnly(id) {
		return nil
	}
	name := id
	if c := p.connection(id); c.Name != "" {
		name = c.Name
	}
	return fmt.Errorf("%w: %q", ErrReadOnlyConnection, name)
}

// mayDelete fails when data of the connection must not be removed.
func (p *Pool) mayDelete(id string) error {
	if p.noDeletes.Load() {
		return ErrNoDelete
	}
	return p.mayWrite(id)
}
