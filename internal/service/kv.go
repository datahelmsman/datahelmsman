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
	return openCached(ctx, p, id, p.kvs,
		func(c config.Connection) error {
			if !config.IsKV(c.Kind) {
				return fmt.Errorf("%w: %q is not a key-value connection", ErrWrongKind, c.Name)
			}
			return nil
		},
		func(ctx context.Context, c config.Connection, dial dialFunc) (*kv.Client, error) {
			return kv.Connect(ctx, c.URI, dial)
		},
		func(c *kv.Client) { _ = c.Close() })
}

// kvWrite returns the client of a connection that may be written to.
func (p *Pool) kvWrite(ctx context.Context, id string) (*kv.Client, error) {
	if err := p.mayWrite(id); err != nil {
		return nil, err
	}
	return p.kvClient(ctx, id)
}

func kvErr(err error) error {
	switch {
	case errors.Is(err, kv.ErrExists):
		return fmt.Errorf("%w: %w", ErrAlreadyExists, err)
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

// KVCreate writes a new string key; an existing one is not replaced.
func (p *Pool) KVCreate(ctx context.Context, conn, name, value string, ttl time.Duration) error {
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.Create(ctx, name, value, ttl))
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
	if err := p.mayDelete(conn); err != nil {
		return err
	}
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.HashDelete(ctx, name, field))
}

// KVSetTTL sets the expiry of a key; zero removes it. An expiry deletes the
// key in the end, so no-delete refuses to set one.
func (p *Pool) KVSetTTL(ctx context.Context, conn, name string, ttl time.Duration) error {
	if ttl > 0 {
		if err := p.mayDelete(conn); err != nil {
			return err
		}
	}
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.SetTTL(ctx, name, ttl))
}

// KVDelete removes a key.
func (p *Pool) KVDelete(ctx context.Context, conn, name string) error {
	if err := p.mayDelete(conn); err != nil {
		return err
	}
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return err
	}
	return kvErr(c.Delete(ctx, name))
}

// KVDeletePrefix removes every key below a prefix and returns how many.
func (p *Pool) KVDeletePrefix(ctx context.Context, conn, prefix string) (int, error) {
	if err := p.mayDelete(conn); err != nil {
		return 0, err
	}
	c, err := p.kvWrite(ctx, conn)
	if err != nil {
		return 0, err
	}
	n, err := c.DeletePrefix(ctx, prefix)
	return n, kvErr(err)
}

// KVExec runs a console command under the connection's limits.
func (p *Pool) KVExec(ctx context.Context, conn, line string) (string, error) {
	c, err := p.kvClient(ctx, conn)
	if err != nil {
		return "", err
	}
	policy := kv.Policy{ReadOnly: p.readOnly(conn), NoDelete: p.noDeletes.Load()}
	out, err := c.Exec(ctx, line, policy)
	if errors.Is(err, kv.ErrForbidden) {
		return "", fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return out, err
}
