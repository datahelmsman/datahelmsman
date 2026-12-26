// Package cb browses a self-hosted Couchbase Server through its query
// service (SQL++ over HTTP): buckets, scopes, collections, their documents
// and a console. It is the sixth kind of view. It speaks plain HTTP so it has
// no SDK to depend on and the SSH tunnel plugs into the HTTP transport.
package cb

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

var (
	// ErrNotFound reports a missing bucket, scope or collection.
	ErrNotFound = errors.New("not found")
	// ErrForbidden reports a statement the console refuses.
	ErrForbidden = errors.New("statement not allowed")
	// ErrBadInput reports unusable user input.
	ErrBadInput = errors.New("invalid input")
	// ErrStatement wraps an error the server reports for a statement.
	ErrStatement = errors.New("server error")
)

// PageRows is the number of documents per page, MaxCell the bytes shown per
// document, MaxBody the largest response read.
const (
	PageRows = 50
	MaxCell  = 4096
	MaxBody  = 32 << 20
)

// Client talks to one query service.
type Client struct {
	http     *http.Client
	endpoint string
	user, pw string
}

// ParseURI validates couchbase://[user:password@]host[:8093][?tls=true&skip_verify=true]
// and returns the endpoint of the query service (18093 with tls=true).
func ParseURI(raw string) (endpoint, user, password string, skipVerify bool, err error) {
	parsed, err := safeurl.Parse(raw)
	if err != nil {
		return "", "", "", false, fmt.Errorf("couchbase uri: %w", err)
	}
	if parsed.Scheme != "couchbase" {
		return "", "", "", false, fmt.Errorf("couchbase uri must start with couchbase://")
	}
	if parsed.Hostname() == "" {
		return "", "", "", false, fmt.Errorf("couchbase uri needs a host")
	}
	secure := false
	for key, values := range parsed.Query() {
		value := strings.ToLower(values[len(values)-1]) == "true"
		switch key {
		case "tls":
			secure = value
		case "skip_verify":
			skipVerify = value
		default:
			return "", "", "", false, fmt.Errorf("couchbase uri: option %q is not allowed", key)
		}
	}
	port, scheme := parsed.Port(), "http"
	if secure {
		scheme = "https"
	}
	if port == "" {
		port = "8093"
		if secure {
			port = "18093"
		}
	}
	password, _ = parsed.User.Password()
	return scheme + "://" + net.JoinHostPort(parsed.Hostname(), port), parsed.User.Username(), password, skipVerify, nil
}

// Connect opens a client and checks the server answers.
func Connect(ctx context.Context, uri string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*Client, error) {
	endpoint, user, pw, skip, err := ParseURI(uri)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: skip, MinVersion: tls.VersionTLS12}, //nolint:gosec // asked for by the user
		MaxIdleConns: 4, IdleConnTimeout: time.Minute}
	if dial != nil {
		transport.DialContext = dial
	}
	c := &Client{http: &http.Client{Transport: transport, Timeout: 60 * time.Second}, endpoint: endpoint, user: user, pw: pw}
	if _, err := c.query(ctx, "SELECT 1", nil, false); err != nil {
		return nil, err
	}
	return c, nil
}

// Close releases idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

type response struct {
	Results []json.RawMessage `json:"results"`
	Status  string            `json:"status"`
	Errors  []struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	} `json:"errors"`
}

// query runs one statement. readonly asks the server itself to refuse
// anything that changes data.
func (c *Client) query(ctx context.Context, statement string, args []any, readonly bool) ([]json.RawMessage, error) {
	// request_plus makes an index include earlier writes before it answers.
	// Sequential scans of unindexed collections can still lag behind.
	body := map[string]any{"statement": statement, "scan_consistency": "request_plus"}
	if len(args) > 0 {
		body["args"] = args
	}
	if readonly {
		body["readonly"] = true
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/query/service", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pw)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couchbase: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxBody))
	if err != nil {
		return nil, fmt.Errorf("couchbase: %w", err)
	}
	if res.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("couchbase: user or password refused")
	}
	var out response
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("couchbase: unexpected answer (%s)", res.Status)
	}
	if len(out.Errors) > 0 || (out.Status != "success" && out.Status != "") {
		msg := res.Status
		if len(out.Errors) > 0 {
			msg = out.Errors[0].Msg
		}
		return nil, fmt.Errorf("%w: %s", ErrStatement, msg)
	}
	return out.Results, nil
}

// Keyspace is a collection with its bucket and scope.
type Keyspace struct{ Bucket, Scope, Collection string }

// Keyspaces lists every collection. The default collection of a bucket is
// listed as bucket._default._default.
func (c *Client) Keyspaces(ctx context.Context) ([]Keyspace, error) {
	rows, err := c.query(ctx, "SELECT `bucket`, `scope`, name FROM system:keyspaces ORDER BY name", nil, true)
	if err != nil {
		return nil, err
	}
	var out []Keyspace
	for _, raw := range rows {
		var r struct{ Bucket, Scope, Name string }
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if r.Bucket == "" {
			out = append(out, Keyspace{Bucket: r.Name, Scope: "_default", Collection: "_default"})
			continue
		}
		out = append(out, Keyspace{Bucket: r.Bucket, Scope: r.Scope, Collection: r.Name})
	}
	sortKeyspaces(out)
	return out, nil
}

func sortKeyspaces(k []Keyspace) {
	sort.Slice(k, func(i, j int) bool {
		if k[i].Bucket != k[j].Bucket {
			return k[i].Bucket < k[j].Bucket
		}
		if k[i].Scope != k[j].Scope {
			return k[i].Scope < k[j].Scope
		}
		return k[i].Collection < k[j].Collection
	})
}

// quote backquotes an identifier.
func quote(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "`\x00") {
		return "", fmt.Errorf("%w: name %q", ErrBadInput, name)
	}
	return "`" + name + "`", nil
}

func path(bucket, scope, collection string) (string, error) {
	parts := make([]string, 0, 3)
	for _, n := range []string{bucket, scope, collection} {
		q, err := quote(n)
		if err != nil {
			return "", err
		}
		parts = append(parts, q)
	}
	return strings.Join(parts, "."), nil
}

// Page is a page of documents or of console rows.
type Page struct {
	Columns []string
	Rows    [][]string
	// Next is the cursor of the following page (an offset), empty at the end.
	Next string
}

// Read returns one page of documents, id and body, in key order. The cursor
// is the number of documents to skip.
func (c *Client) Read(ctx context.Context, bucket, scope, collection, cursor string) (Page, error) {
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return Page{}, fmt.Errorf("%w: cursor", ErrBadInput)
		}
		offset = n
	}
	known, err := c.Keyspaces(ctx)
	if err != nil {
		return Page{}, err
	}
	found := false
	for _, k := range known {
		found = found || (k.Bucket == bucket && k.Scope == scope && k.Collection == collection)
	}
	if !found {
		return Page{}, fmt.Errorf("%w: %s.%s.%s", ErrNotFound, bucket, scope, collection)
	}
	from, err := path(bucket, scope, collection)
	if err != nil {
		return Page{}, err
	}
	rows, err := c.query(ctx, fmt.Sprintf("SELECT META(d).id AS id, d AS doc FROM %s AS d ORDER BY META(d).id LIMIT %d OFFSET %d", from, PageRows+1, offset), nil, true)
	if err != nil {
		return Page{}, err
	}
	page := Page{Columns: []string{"id", "document"}}
	for i, raw := range rows {
		if i == PageRows {
			page.Next = strconv.Itoa(offset + PageRows)
			break
		}
		var r struct {
			ID  string          `json:"id"`
			Doc json.RawMessage `json:"doc"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return Page{}, err
		}
		page.Rows = append(page.Rows, []string{r.ID, cut(string(r.Doc))})
	}
	return page, nil
}

func cut(text string) string {
	if len(text) > MaxCell {
		return strings.ToValidUTF8(text[:MaxCell], "") + "…"
	}
	return text
}
