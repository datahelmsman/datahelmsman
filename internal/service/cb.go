package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/datahelmsman/datahelmsman/internal/cb"
	"github.com/datahelmsman/datahelmsman/internal/config"
)

// ErrCBNotFound reports a missing bucket, scope or collection.
var ErrCBNotFound = errors.New("collection not found")

func (p *Pool) cbClient(ctx context.Context, id string) (*cb.Client, error) {
	return openCached(ctx, p, id, p.cbs,
		func(c config.Connection) error {
			if !config.IsCB(c.Kind) {
				return fmt.Errorf("%w: %q is not a Couchbase connection", ErrWrongKind, c.Name)
			}
			return nil
		},
		func(ctx context.Context, c config.Connection, dial dialFunc) (*cb.Client, error) {
			return cb.Connect(ctx, c.URI, dial)
		},
		func(c *cb.Client) { c.Close() })
}

func cbErr(err error) error {
	switch {
	case errors.Is(err, cb.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrCBNotFound, err)
	case errors.Is(err, cb.ErrBadInput), errors.Is(err, cb.ErrForbidden), errors.Is(err, cb.ErrStatement):
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return err
}

// CBKeyspaces lists every collection.
func (p *Pool) CBKeyspaces(ctx context.Context, conn string) ([]cb.Keyspace, error) {
	c, err := p.cbClient(ctx, conn)
	if err != nil {
		return nil, err
	}
	k, err := c.Keyspaces(ctx)
	return k, cbErr(err)
}

// CBRead returns one page of documents.
func (p *Pool) CBRead(ctx context.Context, conn, bucket, scope, collection, cursor string) (cb.Page, error) {
	c, err := p.cbClient(ctx, conn)
	if err != nil {
		return cb.Page{}, err
	}
	page, err := c.Read(ctx, bucket, scope, collection, cursor)
	return page, cbErr(err)
}

// CBExec runs a console statement under the connection's limits.
func (p *Pool) CBExec(ctx context.Context, conn, text string, readOnly, noDelete bool) (cb.Page, error) {
	c, err := p.cbClient(ctx, conn)
	if err != nil {
		return cb.Page{}, err
	}
	policy := cb.Policy{ReadOnly: readOnly || p.connection(conn).ReadOnly, NoDelete: noDelete}
	page, err := c.Exec(ctx, text, policy)
	return page, cbErr(err)
}
