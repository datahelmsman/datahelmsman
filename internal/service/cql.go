package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/cql"
)

// ErrCQLNotFound reports a missing keyspace or table.
var ErrCQLNotFound = errors.New("keyspace or table not found")

func (p *Pool) cqlClient(ctx context.Context, id string) (*cql.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.cqls[id]; ok {
		return c, nil
	}
	for _, c := range p.connections {
		if c.ID != id {
			continue
		}
		if !config.IsCQL(c.Kind) {
			return nil, fmt.Errorf("%w: %q is not a Cassandra connection", ErrWrongKind, c.Name)
		}
		client, err := cql.Connect(ctx, c.URI, p.dialer(c))
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", c.Name, err)
		}
		p.cqls[id] = client
		return client, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownConnection, id)
}

func cqlErr(err error) error {
	switch {
	case errors.Is(err, cql.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrCQLNotFound, err)
	case errors.Is(err, cql.ErrBadInput), errors.Is(err, cql.ErrForbidden), errors.Is(err, cql.ErrStatement):
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return err
}

// CQLKeyspaces lists the keyspaces.
func (p *Pool) CQLKeyspaces(ctx context.Context, conn string) ([]string, error) {
	c, err := p.cqlClient(ctx, conn)
	if err != nil {
		return nil, err
	}
	names, err := c.Keyspaces(ctx)
	return names, cqlErr(err)
}

// CQLTables lists the tables of a keyspace.
func (p *Pool) CQLTables(ctx context.Context, conn, keyspace string) ([]cql.Table, error) {
	c, err := p.cqlClient(ctx, conn)
	if err != nil {
		return nil, err
	}
	tables, err := c.Tables(ctx, keyspace)
	return tables, cqlErr(err)
}

// CQLDescribe returns the structure of a table.
func (p *Pool) CQLDescribe(ctx context.Context, conn, keyspace, table string) (cql.Structure, error) {
	c, err := p.cqlClient(ctx, conn)
	if err != nil {
		return cql.Structure{}, err
	}
	st, err := c.Describe(ctx, keyspace, table)
	return st, cqlErr(err)
}

// CQLRead returns one page of rows.
func (p *Pool) CQLRead(ctx context.Context, conn, keyspace, table, cursor string) (cql.Page, error) {
	c, err := p.cqlClient(ctx, conn)
	if err != nil {
		return cql.Page{}, err
	}
	page, err := c.Read(ctx, keyspace, table, cursor)
	return page, cqlErr(err)
}

// CQLExec runs a console statement under the connection's limits.
func (p *Pool) CQLExec(ctx context.Context, conn, text string, readOnly, noDelete bool) (cql.Page, error) {
	c, err := p.cqlClient(ctx, conn)
	if err != nil {
		return cql.Page{}, err
	}
	policy := cql.Policy{ReadOnly: readOnly || p.connection(conn).ReadOnly, NoDelete: noDelete}
	page, err := c.Exec(ctx, text, policy)
	return page, cqlErr(err)
}
