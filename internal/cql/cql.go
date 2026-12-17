// Package cql browses Cassandra-compatible servers (Apache Cassandra,
// ScyllaDB): keyspaces, tables, their columns and rows, and runs CQL. It is
// the fifth kind of view. CQL is not SQL: there are no joins, rows are found
// by partition key, and a full table scan is something to avoid, so rows are
// read a page at a time and nothing here edits rows by key.
package cql

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/gocql/gocql"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

var (
	// ErrNotFound reports a missing keyspace or table.
	ErrNotFound = errors.New("not found")
	// ErrForbidden reports a statement the console refuses.
	ErrForbidden = errors.New("statement not allowed")
	// ErrBadInput reports unusable user input.
	ErrBadInput = errors.New("invalid input")
	// ErrStatement wraps an error of the server for a statement; the text is
	// meant for the user.
	ErrStatement = errors.New("server error")
)

// PageRows is the number of rows read per page, MaxCell the bytes shown per
// value.
const (
	PageRows = 50
	MaxCell  = 4096
)

// Client is an open session.
type Client struct{ session *gocql.Session }

// ParseURI validates cassandra://[user:password@]host[:9042][/keyspace]
// [?tls=true&skip_verify=true] and returns the cluster configuration.
func ParseURI(raw string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*gocql.ClusterConfig, error) {
	parsed, err := safeurl.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("cassandra uri: %w", err)
	}
	if parsed.Scheme != "cassandra" {
		return nil, fmt.Errorf("cassandra uri must start with cassandra://")
	}
	if parsed.Hostname() == "" {
		return nil, fmt.Errorf("cassandra uri needs a host")
	}
	secure, skip := false, false
	for key, values := range parsed.Query() {
		value := values[len(values)-1] == "true"
		switch key {
		case "tls":
			secure = value
		case "skip_verify":
			skip = value
		default:
			return nil, fmt.Errorf("cassandra uri: option %q is not allowed", key)
		}
	}
	port := 9042
	if p := parsed.Port(); p != "" {
		if _, err := fmt.Sscanf(p, "%d", &port); err != nil {
			return nil, fmt.Errorf("cassandra uri: bad port")
		}
	}
	cluster := gocql.NewCluster(parsed.Hostname())
	cluster.Port = port
	cluster.Keyspace = strings.TrimPrefix(parsed.Path, "/")
	cluster.Timeout = 15 * time.Second
	cluster.ConnectTimeout = 10 * time.Second
	cluster.DisableInitialHostLookup = dial != nil // nodes' own addresses are not reachable through a tunnel
	cluster.Consistency = gocql.LocalOne
	if user := parsed.User.Username(); user != "" {
		password, _ := parsed.User.Password()
		cluster.Authenticator = gocql.PasswordAuthenticator{Username: user, Password: password}
	}
	if secure {
		cluster.SslOpts = &gocql.SslOptions{Config: &tls.Config{ServerName: parsed.Hostname(), InsecureSkipVerify: skip}, EnableHostVerification: !skip} //nolint:gosec // the user asked for skip_verify
	}
	if dial != nil {
		cluster.Dialer = dialer(dial)
	}
	return cluster, nil
}

type dialer func(ctx context.Context, network, addr string) (net.Conn, error)

func (d dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d(ctx, network, addr)
}

// Connect opens a session.
func Connect(_ context.Context, uri string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*Client, error) {
	cluster, err := ParseURI(uri, dial)
	if err != nil {
		return nil, err
	}
	session, err := cluster.CreateSession()
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	return &Client{session: session}, nil
}

// Close ends the session.
func (c *Client) Close() { c.session.Close() }

// Ping checks that the server answers.
func (c *Client) Ping(ctx context.Context) error {
	return c.session.Query(`SELECT release_version FROM system.local`).WithContext(ctx).Exec()
}

var systemKeyspaces = map[string]bool{
	"system": true, "system_schema": true, "system_auth": true, "system_distributed": true, "system_traces": true,
	"system_views": true, "system_virtual_schema": true, "system_distributed_everywhere": true, "system_replicated_keys": true,
}

// Keyspaces lists the keyspaces of the user.
func (c *Client) Keyspaces(ctx context.Context) ([]string, error) {
	iter := c.session.Query(`SELECT keyspace_name FROM system_schema.keyspaces`).WithContext(ctx).Iter()
	var names []string
	var name string
	for iter.Scan(&name) {
		if !systemKeyspaces[name] {
			names = append(names, name)
		}
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("list keyspaces: %w", err)
	}
	sort.Strings(names)
	return names, nil
}

// Table is a table or materialized view.
type Table struct {
	Name string
	View bool
}

// Tables lists the tables and materialized views of a keyspace.
func (c *Client) Tables(ctx context.Context, keyspace string) ([]Table, error) {
	known, err := c.Keyspaces(ctx)
	if err != nil {
		return nil, err
	}
	if !contains(known, keyspace) {
		return nil, fmt.Errorf("%w: keyspace %q", ErrNotFound, keyspace)
	}
	var tables []Table
	var name string
	iter := c.session.Query(`SELECT table_name FROM system_schema.tables WHERE keyspace_name = ?`, keyspace).WithContext(ctx).Iter()
	for iter.Scan(&name) {
		tables = append(tables, Table{Name: name})
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	iter = c.session.Query(`SELECT view_name FROM system_schema.views WHERE keyspace_name = ?`, keyspace).WithContext(ctx).Iter()
	for iter.Scan(&name) {
		tables = append(tables, Table{Name: name, View: true})
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("list views: %w", err)
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i].Name < tables[j].Name })
	return tables, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Column is a column of a table. Kind is partition_key, clustering, static or
// regular; Position orders key columns.
type Column struct {
	Name, Type, Kind string
	Position         int
	// Descending marks a clustering column ordered high to low.
	Descending bool
}

// Index is a secondary index.
type Index struct{ Name, Kind, Target string }

// Structure is what Describe returns.
type Structure struct {
	Keyspace, Table string
	View            bool
	Columns         []Column
	Indexes         []Index
}

// Describe reads the columns and indexes of a table.
func (c *Client) Describe(ctx context.Context, keyspace, table string) (Structure, error) {
	st := Structure{Keyspace: keyspace, Table: table}
	iter := c.session.Query(`SELECT column_name, type, kind, position, clustering_order FROM system_schema.columns WHERE keyspace_name = ? AND table_name = ?`, keyspace, table).WithContext(ctx).Iter()
	var name, typ, kind, order string
	var position int
	for iter.Scan(&name, &typ, &kind, &position, &order) {
		if kind == "partition_key" {
			kind = "partition key"
		}
		st.Columns = append(st.Columns, Column{Name: name, Type: typ, Kind: kind, Position: position, Descending: order == "desc"})
	}
	if err := iter.Close(); err != nil {
		return st, fmt.Errorf("columns: %w", err)
	}
	if len(st.Columns) == 0 {
		var view string
		if err := c.session.Query(`SELECT view_name FROM system_schema.views WHERE keyspace_name = ? AND view_name = ?`, keyspace, table).WithContext(ctx).Scan(&view); err != nil {
			return st, fmt.Errorf("%w: table %q.%q", ErrNotFound, keyspace, table)
		}
	}
	rank := func(kind string) int {
		switch kind {
		case "partition key":
			return 0
		case "clustering":
			return 1
		case "static":
			return 2
		}
		return 3
	}
	sort.SliceStable(st.Columns, func(i, j int) bool {
		a, b := st.Columns[i], st.Columns[j]
		if rank(a.Kind) != rank(b.Kind) {
			return rank(a.Kind) < rank(b.Kind)
		}
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.Name < b.Name
	})
	iter = c.session.Query(`SELECT index_name, kind, options FROM system_schema.indexes WHERE keyspace_name = ? AND table_name = ?`, keyspace, table).WithContext(ctx).Iter()
	var options map[string]string
	for iter.Scan(&name, &kind, &options) {
		st.Indexes = append(st.Indexes, Index{Name: name, Kind: kind, Target: options["target"]})
	}
	_ = iter.Close()
	return st, nil
}

// Quote quotes an identifier for CQL.
func Quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// DDL renders CREATE TABLE from the structure.
func (st Structure) DDL() string {
	var lines, partition, clustering, order []string
	for _, col := range st.Columns {
		line := "  " + Quote(col.Name) + " " + col.Type
		if col.Kind == "static" {
			line += " STATIC"
		}
		lines = append(lines, line)
		switch col.Kind {
		case "partition key":
			partition = append(partition, Quote(col.Name))
		case "clustering":
			clustering = append(clustering, Quote(col.Name))
			dir := "ASC"
			if col.Descending {
				dir = "DESC"
			}
			order = append(order, Quote(col.Name)+" "+dir)
		}
	}
	key := "(" + strings.Join(partition, ", ") + ")"
	if len(partition) == 1 {
		key = partition[0]
	}
	if len(clustering) > 0 {
		key = "(" + key + ", " + strings.Join(clustering, ", ") + ")"
	} else if len(partition) > 1 {
		key = "(" + key + ")"
	}
	lines = append(lines, "  PRIMARY KEY "+key)
	text := "CREATE TABLE " + Quote(st.Keyspace) + "." + Quote(st.Table) + " (\n" + strings.Join(lines, ",\n") + "\n)"
	if len(order) > 0 {
		text += " WITH CLUSTERING ORDER BY (" + strings.Join(order, ", ") + ")"
	}
	return text + ";"
}

// Page is one page of rows.
type Page struct {
	Columns []string
	Rows    [][]string
	// Next is an opaque cursor for the following page, empty at the end.
	Next string
}

// Read returns one page of a table. The statement is built from quoted
// identifiers; the cursor is the driver's paging state.
func (c *Client) Read(ctx context.Context, keyspace, table, cursor string) (Page, error) {
	var state []byte
	if cursor != "" {
		var err error
		if state, err = base64.RawURLEncoding.DecodeString(cursor); err != nil {
			return Page{}, fmt.Errorf("%w: bad cursor", ErrBadInput)
		}
	}
	query := c.session.Query(`SELECT * FROM ` + Quote(keyspace) + `.` + Quote(table)).WithContext(ctx).PageSize(PageRows).PageState(state)
	page, iter := Page{}, query.Iter()
	if err := readRows(iter, &page, PageRows); err != nil {
		return page, err
	}
	if next := iter.PageState(); len(next) > 0 {
		page.Next = base64.RawURLEncoding.EncodeToString(next)
	}
	return page, iter.Close()
}

func readRows(iter *gocql.Iter, page *Page, limit int) error {
	for _, col := range iter.Columns() {
		page.Columns = append(page.Columns, col.Name)
	}
	for len(page.Rows) < limit {
		data, err := iter.RowData()
		if err != nil {
			return err
		}
		if !iter.Scan(data.Values...) {
			break
		}
		row := make([]string, len(data.Values))
		for i, v := range data.Values {
			row[i] = format(v)
		}
		page.Rows = append(page.Rows, row)
	}
	return nil
}

// format shows a value as text, cut at MaxCell.
func format(pointer any) string {
	var value any
	switch p := pointer.(type) {
	case *string:
		value = *p
	case *[]byte:
		value = "0x" + hex.EncodeToString(*p)
	case *time.Time:
		value = p.UTC().Format(time.RFC3339Nano)
	case *any:
		value = *p
	default:
		value = deref(pointer)
	}
	text := fmt.Sprint(value)
	if len(text) > MaxCell {
		text = strings.ToValidUTF8(text[:MaxCell], "") + "…"
	}
	return text
}

func deref(p any) any {
	switch v := p.(type) {
	case *int:
		return *v
	case *int8:
		return *v
	case *int16:
		return *v
	case *int32:
		return *v
	case *int64:
		return *v
	case *float32:
		return *v
	case *float64:
		return *v
	case *bool:
		return *v
	case *gocql.UUID:
		return v.String()
	case *[]string:
		return *v
	case *map[string]string:
		return *v
	}
	return p
}
