// Package kv browses Redis-compatible key-value servers (Redis, Valkey,
// KeyDB, Dragonfly). It is the third kind of view next to tables and
// documents: keys of different types, not rows.
package kv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

var (
	// ErrNotFound reports a key that does not exist.
	ErrNotFound = errors.New("key not found")
	// ErrExists reports that a key to be created is there already.
	ErrExists  = errors.New("key already exists")
	ErrChanged = errors.New("the key was changed in the meantime")
	// ErrForbidden reports a command the console refuses.
	ErrForbidden = errors.New("command not allowed")
	// ErrBadInput reports unusable user input.
	ErrBadInput = errors.New("invalid input")
)

// Limits keep one request from reading a huge key or a huge keyspace.
const (
	// ScanCount is the COUNT hint of one SCAN step; PageKeys the number of
	// keys a listing page tries to collect.
	ScanCount = 500
	PageKeys  = 100
	// MaxItems caps the elements shown of a collection key.
	MaxItems = 200
	// MaxValue caps the bytes shown of a string value.
	MaxValue = 256 << 10
	// treeScanLimit caps the keys examined to build one level of the tree.
	treeScanLimit = 20000
)

// ParseURI validates redis://[user:password@]host[:port][/db][?tls=true&skip_verify=true]
// and returns the driver options.
func ParseURI(raw string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*redis.Options, error) {
	u, err := safeurl.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("redis uri: %w", err)
	}
	if u.Scheme != "redis" && u.Scheme != "rediss" {
		return nil, errors.New("redis uri must start with redis:// or rediss://")
	}
	if u.Hostname() == "" {
		return nil, errors.New("redis uri needs a host")
	}
	for key := range u.Query() {
		if key != "skip_verify" {
			return nil, fmt.Errorf("redis uri: option %q is not allowed", key)
		}
	}
	// Only the pieces we understand are handed to the driver's parser, so a
	// URI cannot smuggle in other options.
	clean := url.URL{Scheme: u.Scheme, User: u.User, Host: u.Host, Path: u.Path}
	options, err := redis.ParseURL(clean.String())
	if err != nil {
		return nil, fmt.Errorf("redis uri: %w", err)
	}
	if options.TLSConfig != nil && u.Query().Get("skip_verify") == "true" {
		options.TLSConfig.InsecureSkipVerify = true //nolint:gosec // the user asked for skip_verify
	}
	options.DialTimeout, options.ReadTimeout, options.WriteTimeout = 10*time.Second, 30*time.Second, 30*time.Second
	options.MaintNotificationsConfig = nil
	if dial != nil {
		options.Dialer = dial
	}
	return options, nil
}

// Client is a connection to one server.
type Client struct{ rdb *redis.Client }

// Connect opens the connection and checks that the server answers.
func Connect(ctx context.Context, uri string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*Client, error) {
	options, err := ParseURI(uri, dial)
	if err != nil {
		return nil, err
	}
	rdb := redis.NewClient(options)
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &Client{rdb: rdb}, nil
}

// Close releases the connection pool.
func (c *Client) Close() error { return c.rdb.Close() }

// Ping checks the server.
func (c *Client) Ping(ctx context.Context) error { return c.rdb.Ping(ctx).Err() }

// Info returns the INFO sections as name → key → value.
func (c *Client) Info(ctx context.Context) (map[string]map[string]string, error) {
	text, err := c.rdb.Info(ctx).Result()
	if err != nil {
		return nil, fmt.Errorf("info: %w", err)
	}
	sections := map[string]map[string]string{}
	var current map[string]string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "# "):
			current = map[string]string{}
			sections[strings.ToLower(strings.TrimPrefix(line, "# "))] = current
		case current != nil:
			if key, value, ok := strings.Cut(line, ":"); ok {
				current[key] = value
			}
		}
	}
	return sections, nil
}

// KeyInfo describes a key in a listing.
type KeyInfo struct {
	Name string
	Type string
	// TTL is the remaining time to live; zero means no expiry.
	TTL time.Duration
}

// Scan lists keys matching pattern, continuing at cursor. It returns the next
// cursor (0 when the keyspace is exhausted). A step can return few keys, so
// it repeats until it has a page or runs out.
func (c *Client) Scan(ctx context.Context, pattern string, cursor uint64) ([]KeyInfo, uint64, error) {
	if pattern == "" {
		pattern = "*"
	}
	var names []string
	for len(names) < PageKeys {
		batch, next, err := c.rdb.Scan(ctx, cursor, pattern, ScanCount).Result()
		if err != nil {
			return nil, 0, fmt.Errorf("scan: %w", err)
		}
		names = append(names, batch...)
		cursor = next
		if cursor == 0 {
			break
		}
	}
	sort.Strings(names)
	return c.describe(ctx, names), cursor, nil
}

// describe fetches type and TTL of many keys in one round trip.
func (c *Client) describe(ctx context.Context, names []string) []KeyInfo {
	pipe := c.rdb.Pipeline()
	types := make([]*redis.StatusCmd, len(names))
	ttls := make([]*redis.DurationCmd, len(names))
	for i, name := range names {
		types[i], ttls[i] = pipe.Type(ctx, name), pipe.PTTL(ctx, name)
	}
	_, _ = pipe.Exec(ctx)
	keys := make([]KeyInfo, len(names))
	for i, name := range names {
		keys[i] = KeyInfo{Name: name, Type: types[i].Val()}
		if ttl := ttls[i].Val(); ttl > 0 {
			keys[i].TTL = ttl
		}
	}
	return keys
}

// Node is one entry of a key tree level: a "folder" of keys sharing a prefix,
// or a key.
type Node struct {
	Name string
	// Prefix is the full prefix of a folder (ending in the delimiter), Key
	// the full name of a key.
	Prefix, Key string
	// Count is the number of keys below a folder.
	Count int
}

// Tree lists one level of the keyspace grouped by delimiter. It scans the
// keys below prefix, at most treeScanLimit of them; truncated tells that the
// scan stopped early.
func (c *Client) Tree(ctx context.Context, prefix, delimiter string) (nodes []Node, truncated bool, err error) {
	if delimiter == "" {
		delimiter = ":"
	}
	folders := map[string]*Node{}
	var keys []Node
	var cursor uint64
	seen := 0
	match := escapeGlob(prefix) + "*"
	for {
		batch, next, scanErr := c.rdb.Scan(ctx, cursor, match, ScanCount).Result()
		if scanErr != nil {
			return nil, false, fmt.Errorf("scan: %w", scanErr)
		}
		for _, name := range batch {
			seen++
			rest := strings.TrimPrefix(name, prefix)
			if folder, _, ok := strings.Cut(rest, delimiter); ok {
				if node := folders[folder]; node != nil {
					node.Count++
				} else {
					folders[folder] = &Node{Name: folder, Prefix: prefix + folder + delimiter, Count: 1}
				}
				continue
			}
			keys = append(keys, Node{Name: rest, Key: name})
		}
		cursor = next
		if cursor == 0 {
			break
		}
		if seen >= treeScanLimit {
			truncated = true
			break
		}
	}
	for _, node := range folders {
		nodes = append(nodes, *node)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	sort.Slice(keys, func(i, j int) bool { return keys[i].Name < keys[j].Name })
	return append(nodes, keys...), truncated, nil
}

// escapeGlob escapes the characters that have a meaning in a SCAN pattern.
func escapeGlob(s string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`).Replace(s)
}

// Value is the content of a key, shaped by its type.
type Value struct {
	Name string
	Type string
	TTL  time.Duration
	// Size is the length (strings: bytes; collections: elements).
	Size int64
	// String holds a string value; Binary is set when it is not valid UTF-8.
	String string
	Binary bool
	// Items holds list and set members; Pairs hash fields and sorted-set
	// members (field → value or score); Entries stream entries.
	Items   []string
	Pairs   [][2]string
	Entries []StreamEntry
	// Truncated notes that only the first MaxItems elements are shown.
	Truncated bool
}

// StreamEntry is one entry of a stream.
type StreamEntry struct {
	ID     string
	Fields [][2]string
}

// Get reads a key.
func (c *Client) Get(ctx context.Context, name string) (Value, error) {
	typ, err := c.rdb.Type(ctx, name).Result()
	if err != nil {
		return Value{}, fmt.Errorf("type: %w", err)
	}
	if typ == "none" {
		return Value{}, ErrNotFound
	}
	value := Value{Name: name, Type: typ}
	if ttl, err := c.rdb.PTTL(ctx, name).Result(); err == nil && ttl > 0 {
		value.TTL = ttl
	}
	switch typ {
	case "string":
		size, _ := c.rdb.StrLen(ctx, name).Result()
		value.Size = size
		end := int64(MaxValue - 1)
		text, err := c.rdb.GetRange(ctx, name, 0, end).Result()
		if err != nil {
			return Value{}, fmt.Errorf("get: %w", err)
		}
		value.Truncated = size > MaxValue
		value.String = text
		value.Binary = !validUTF8(text)
	case "list":
		value.Size, _ = c.rdb.LLen(ctx, name).Result()
		items, err := c.rdb.LRange(ctx, name, 0, MaxItems-1).Result()
		if err != nil {
			return Value{}, fmt.Errorf("lrange: %w", err)
		}
		value.Items, value.Truncated = items, value.Size > MaxItems
	case "set":
		value.Size, _ = c.rdb.SCard(ctx, name).Result()
		members, _, err := c.rdb.SScan(ctx, name, 0, "*", MaxItems).Result()
		if err != nil {
			return Value{}, fmt.Errorf("sscan: %w", err)
		}
		sort.Strings(members)
		value.Items, value.Truncated = members, value.Size > int64(len(members))
	case "hash":
		value.Size, _ = c.rdb.HLen(ctx, name).Result()
		flat, _, err := c.rdb.HScan(ctx, name, 0, "*", MaxItems).Result()
		if err != nil {
			return Value{}, fmt.Errorf("hscan: %w", err)
		}
		for i := 0; i+1 < len(flat); i += 2 {
			value.Pairs = append(value.Pairs, [2]string{flat[i], flat[i+1]})
		}
		sort.Slice(value.Pairs, func(i, j int) bool { return value.Pairs[i][0] < value.Pairs[j][0] })
		value.Truncated = value.Size > int64(len(value.Pairs))
	case "zset":
		value.Size, _ = c.rdb.ZCard(ctx, name).Result()
		members, err := c.rdb.ZRangeWithScores(ctx, name, 0, MaxItems-1).Result()
		if err != nil {
			return Value{}, fmt.Errorf("zrange: %w", err)
		}
		for _, m := range members {
			value.Pairs = append(value.Pairs, [2]string{fmt.Sprint(m.Member), strconv.FormatFloat(m.Score, 'g', -1, 64)})
		}
		value.Truncated = value.Size > MaxItems
	case "stream":
		value.Size, _ = c.rdb.XLen(ctx, name).Result()
		entries, err := c.rdb.XRevRangeN(ctx, name, "+", "-", MaxItems).Result()
		if err != nil {
			return Value{}, fmt.Errorf("xrange: %w", err)
		}
		for _, entry := range entries {
			e := StreamEntry{ID: entry.ID}
			for field, v := range entry.Values {
				e.Fields = append(e.Fields, [2]string{field, fmt.Sprint(v)})
			}
			sort.Slice(e.Fields, func(i, j int) bool { return e.Fields[i][0] < e.Fields[j][0] })
			value.Entries = append(value.Entries, e)
		}
		value.Truncated = value.Size > MaxItems
	}
	return value, nil
}

func validUTF8(s string) bool { return strings.ToValidUTF8(s, "\x00") == s }

// SetString stores a string value. keepTTL leaves an existing expiry alone.
// Create writes a new string key and leaves an existing one alone; ttl zero
// means no expiry.
func (c *Client) Create(ctx context.Context, name, value string, ttl time.Duration) error {
	if name == "" {
		return fmt.Errorf("%w: key name is required", ErrBadInput)
	}
	err := c.rdb.SetArgs(ctx, name, value, redis.SetArgs{Mode: "NX", TTL: max(ttl, 0)}).Err()
	if errors.Is(err, redis.Nil) {
		return ErrExists
	}
	return err
}

func (c *Client) SetString(ctx context.Context, name, value string, keepTTL bool) error {
	if name == "" {
		return fmt.Errorf("%w: key name is required", ErrBadInput)
	}
	args := redis.SetArgs{}
	if keepTTL {
		args.KeepTTL = true
	}
	return c.rdb.SetArgs(ctx, name, value, args).Err()
}

// ReplaceString changes an existing string key and keeps its expiry. It fails
// with ErrChanged when the key is no longer a string holding old.
func (c *Client) ReplaceString(ctx context.Context, name, old, value string) error {
	err := c.rdb.Watch(ctx, func(tx *redis.Tx) error {
		current, err := tx.Get(ctx, name).Result()
		if err != nil || current != old {
			return ErrChanged
		}
		_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			pipe.SetArgs(ctx, name, value, redis.SetArgs{KeepTTL: true})
			return nil
		})
		return err
	}, name)
	if errors.Is(err, redis.TxFailedErr) {
		return ErrChanged
	}
	return err
}

// HashSet sets one field of a hash.
func (c *Client) HashSet(ctx context.Context, name, field, value string) error {
	if name == "" || field == "" {
		return fmt.Errorf("%w: key and field are required", ErrBadInput)
	}
	return c.rdb.HSet(ctx, name, field, value).Err()
}

// HashDelete removes one field of a hash.
func (c *Client) HashDelete(ctx context.Context, name, field string) error {
	return c.rdb.HDel(ctx, name, field).Err()
}

// SetTTL sets the expiry; a zero duration removes it.
func (c *Client) SetTTL(ctx context.Context, name string, ttl time.Duration) error {
	if ttl <= 0 {
		return c.rdb.Persist(ctx, name).Err()
	}
	ok, err := c.rdb.PExpire(ctx, name, ttl).Result()
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// Delete removes a key.
func (c *Client) Delete(ctx context.Context, name string) error {
	removed, err := c.rdb.Unlink(ctx, name).Result()
	if err != nil {
		return err
	}
	if removed == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePrefix removes every key below prefix and returns how many.
func (c *Client) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	if prefix == "" {
		return 0, fmt.Errorf("%w: a prefix is required", ErrBadInput)
	}
	var cursor uint64
	total := 0
	for {
		batch, next, err := c.rdb.Scan(ctx, cursor, escapeGlob(prefix)+"*", ScanCount).Result()
		if err != nil {
			return total, err
		}
		if len(batch) > 0 {
			removed, err := c.rdb.Unlink(ctx, batch...).Result()
			if err != nil {
				return total, err
			}
			total += int(removed)
		}
		if cursor = next; cursor == 0 {
			return total, nil
		}
	}
}

var redisNil = redis.Nil

func sortStrings(s []string) { sort.Strings(s) }
