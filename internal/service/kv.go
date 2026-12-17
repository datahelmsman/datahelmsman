package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/kv"
)

// ErrKeyNotFound reports a missing key.
var ErrKeyNotFound = errors.New("key not found")

// kvClient returns the open key-value client of a connection, opening it on
// first use.
func (p *Pool) kvClient(ctx context.Context, id string) (*kv.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.kvs[id]; ok {
		return c, nil
	}
	for _, c := range p.connections {
		if c.ID != id {
			continue
		}
		if !config.IsKV(c.Kind) {
			return nil, fmt.Errorf("%w: %q is not a key-value connection", ErrWrongKind, c.Name)
		}
		client, err := kv.Connect(ctx, c.URI, p.dialer(c))
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", c.Name, err)
		}
		p.kvs[id] = client
		return client, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownConnection, id)
}

// kvWrite returns the client of a connection that may be written to.
func (p *Pool) kvWrite(ctx context.Context, id string) (*kv.Client, error) {
	if c := p.connection(id); c.ID != "" && c.ReadOnly {
		return nil, fmt.Errorf("%w: %q", ErrReadOnlyConnection, c.Name)
	}
	return p.kvClient(ctx, id)
}

func kvErr(err error) error {
	switch {
	case errors.Is(err, kv.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrKeyNotFound, err)
	case errors.Is(err, kv.ErrBadInput):
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return err
}

// KVInfo returns the server's INFO sections.
func (p *Pool) KVInfo(ctx context.Context, conn string) (map[string]map[string]string, error) {
	c, err := p.kvClient(ctx, conn)
	if err != nil {
		return nil, err
	}
	return c.Info(ctx)
}

// KVTree lists one level of the keyspace below prefix.
func (p *Pool) KVTree(ctx context.Context, conn, prefix string) ([]kv.Node, bool, error) {
	c, err := p.kvClient(ctx, conn)
	if err != nil {
		return nil, false, err
	}
	nodes, truncated, err := c.Tree(ctx, prefix, ":")
	return nodes, truncated, kvErr(err)
}

// KVScan lists keys matching a pattern, continuing at cursor.
func (p *Pool) KVScan(ctx context.Context, conn, pattern string, cursor uint64) ([]kv.KeyInfo, uint64, error) {
	c, err := p.kvClient(ctx, conn)
	if err != nil {
		return nil, 0, err
	}
	keys, next, err := c.Scan(ctx, pattern, cursor)
	return keys, next, kvErr(err)
}

// KVGet reads one key.
func (p *Pool) KVGet(ctx context.Context, conn, name string) (kv.Value, error) {
	c, err := p.kvClient(ctx, conn)
	if err != nil {
		return kv.Value{}, err
	}
	v, err := c.Get(ctx, name)
	return v, kvErr(err)
}

// KVSetString writes a string key; ttl zero keeps (when keep) or removes the expiry.
func (p *Pool) KVSetString(ctx context.Context, conn, name, value string, keepTTL bool) error {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.SetString(ctx, name, value, keepTTL))
}

// KVHashSet sets one field of a hash.
func (p *Pool) KVHashSet(ctx context.Context, conn, name, field, value string) error {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.HashSet(ctx, name, field, value))
}

// KVHashDelete removes one field of a hash.
func (p *Pool) KVHashDelete(ctx context.Context, conn, name, field string) error {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.HashDelete(ctx, name, field))
}

// KVSetTTL sets the expiry of a key; zero removes it.
func (p *Pool) KVSetTTL(ctx context.Context, conn, name string, ttl time.Duration) error {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.SetTTL(ctx, name, ttl))
}

// KVDelete removes a key.
func (p *Pool) KVDelete(ctx context.Context, conn, name string) error {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.Delete(ctx, name))
}

// KVDeletePrefix removes every key below a prefix and returns how many.
func (p *Pool) KVDeletePrefix(ctx context.Context, conn, prefix string) (int, error) {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return 0, err
	}
	n, err := c.DeletePrefix(ctx, prefix)
	return n, kvErr(err)
}

// KVExec runs a console command under the connection's limits.
func (p *Pool) KVExec(ctx context.Context, conn, line string, readOnly, noDelete bool) (string, error) {
	c, err := p.kvClient(ctx, conn)
	if err != nil {
		return "", err
	}
	policy := kv.Policy{ReadOnly: readOnly || p.connection(conn).ReadOnly, NoDelete: noDelete}
	out, err := c.Exec(ctx, line, policy)
	if errors.Is(err, kv.ErrForbidden) {
		return "", fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return out, err
}
