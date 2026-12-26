package kv

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Policy limits what a console command may do.
type Policy struct {
	// ReadOnly allows only commands that read; NoDelete refuses commands that
	// remove data.
	ReadOnly, NoDelete bool
}

// never are refused for everyone: they change the connection's state (which
// is pooled and shared), block, reconfigure or stop the server, or let the
// user escape the policy.
var never = setOf("SHUTDOWN", "DEBUG", "CONFIG", "REPLICAOF", "SLAVEOF", "MODULE", "MONITOR", "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE",
	"UNSUBSCRIBE", "PUNSUBSCRIBE", "SYNC", "PSYNC", "ACL", "CLUSTER", "FAILOVER", "MIGRATE", "SAVE", "AUTH", "HELLO", "SELECT", "CLIENT",
	"MULTI", "EXEC", "DISCARD", "WATCH", "UNWATCH", "RESET", "QUIT", "WAIT", "WAITAOF", "BLPOP", "BRPOP", "BLMOVE", "BRPOPLPUSH", "BLMPOP",
	"BZPOPMIN", "BZPOPMAX", "BZMPOP", "READONLY", "READWRITE")

// scripts can do anything; they are only allowed without policy.
var scripts = setOf("EVAL", "EVALSHA", "EVAL_RO", "EVALSHA_RO", "FCALL", "FCALL_RO", "FUNCTION", "SCRIPT")

var reads = setOf("GET", "MGET", "STRLEN", "GETRANGE", "SUBSTR", "EXISTS", "TTL", "PTTL", "EXPIRETIME", "PEXPIRETIME", "TYPE", "KEYS", "SCAN",
	"DBSIZE", "INFO", "PING", "ECHO", "TIME", "HGET", "HGETALL", "HMGET", "HKEYS", "HVALS", "HLEN", "HEXISTS", "HSCAN", "HSTRLEN", "HRANDFIELD",
	"LRANGE", "LLEN", "LINDEX", "LPOS", "SMEMBERS", "SCARD", "SISMEMBER", "SMISMEMBER", "SSCAN", "SRANDMEMBER", "SINTER", "SUNION", "SDIFF",
	"SINTERCARD", "ZRANGE", "ZRANGEBYSCORE", "ZRANGEBYLEX", "ZREVRANGE", "ZREVRANGEBYSCORE", "ZSCORE", "ZMSCORE", "ZCARD", "ZCOUNT",
	"ZLEXCOUNT", "ZRANK", "ZREVRANK", "ZSCAN", "ZRANDMEMBER", "XRANGE", "XREVRANGE", "XLEN", "XINFO", "OBJECT", "MEMORY", "DUMP", "BITCOUNT",
	"BITPOS", "GETBIT", "PFCOUNT", "GEOPOS", "GEODIST", "GEOHASH", "GEORADIUS_RO", "GEOSEARCH", "COMMAND", "SORT_RO", "LOLWUT", "RANDOMKEY",
	"LCS", "JSON.GET", "JSON.MGET", "JSON.TYPE", "JSON.STRLEN", "JSON.OBJKEYS")

var removes = setOf("DEL", "UNLINK", "FLUSHDB", "FLUSHALL", "HDEL", "LPOP", "RPOP", "LREM", "LTRIM", "SREM", "SPOP", "ZREM", "ZREMRANGEBYRANK",
	"ZREMRANGEBYSCORE", "ZREMRANGEBYLEX", "ZPOPMIN", "ZPOPMAX", "XDEL", "XTRIM", "GETDEL", "GETEX", "LMPOP", "LMOVE", "RPOPLPUSH", "SMOVE",
	"RENAME", "RENAMENX", "MOVE", "RESTORE", "SETRANGE", "JSON.DEL", "JSON.FORGET",
	// an expiry removes the key later
	"EXPIRE", "PEXPIRE", "EXPIREAT", "PEXPIREAT", "SETEX", "PSETEX")

func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// expires reports whether a SET command gives the key an expiry.
func expires(args []string) bool {
	for _, option := range args[min(len(args), 3):] {
		switch strings.ToUpper(option) {
		case "EX", "PX", "EXAT", "PXAT":
			return true
		}
	}
	return false
}

// Check applies the policy to a command.
func (p Policy) Check(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: empty command", ErrBadInput)
	}
	name := strings.ToUpper(args[0])
	switch {
	case never[name]:
		return fmt.Errorf("%w: %s is not available in this console", ErrForbidden, name)
	case scripts[name] && (p.ReadOnly || p.NoDelete):
		return fmt.Errorf("%w: scripts cannot be checked, so they are refused on this connection", ErrForbidden)
	case p.ReadOnly && !reads[name]:
		return fmt.Errorf("%w: %s changes data, but this connection is read-only", ErrForbidden, name)
	case p.NoDelete && (removes[name] || name == "SET" && expires(args)):
		return fmt.Errorf("%w: %s removes data, which is disabled", ErrForbidden, name)
	}
	return nil
}

// SplitCommand splits a command line like redis-cli: words separated by
// spaces, with "double" (backslash escapes) and 'single' quoted words.
func SplitCommand(line string) ([]string, error) {
	var (
		args  []string
		word  strings.Builder
		in    bool
		quote rune
	)
	runes := []rune(line)
	flush := func() {
		if in {
			args = append(args, word.String())
			word.Reset()
			in = false
		}
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote != 0:
			switch {
			case r == '\\' && quote == '"' && i+1 < len(runes):
				i++
				switch runes[i] {
				case 'n':
					word.WriteRune('\n')
				case 't':
					word.WriteRune('\t')
				case 'r':
					word.WriteRune('\r')
				default:
					word.WriteRune(runes[i])
				}
			case r == '\\' && quote == '\'' && i+1 < len(runes) && runes[i+1] == '\'':
				i++
				word.WriteRune('\'')
			case r == quote:
				quote = 0
			default:
				word.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, in = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
		default:
			word.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%w: unbalanced quotes", ErrBadInput)
	}
	flush()
	return args, nil
}

// Exec runs one command after the policy check and returns the reply
// formatted like redis-cli prints it.
func (c *Client) Exec(ctx context.Context, line string, policy Policy) (string, error) {
	args, err := SplitCommand(line)
	if err != nil {
		return "", err
	}
	if err := policy.Check(args); err != nil {
		return "", err
	}
	// Emptying a database is a typo away: it needs an explicit CONFIRM,
	// which is not sent to the server.
	if name := strings.ToUpper(args[0]); name == "FLUSHALL" || name == "FLUSHDB" {
		if last := args[len(args)-1]; len(args) < 2 || last != "CONFIRM" {
			return "", fmt.Errorf("%w: %s removes every key; to run it, add CONFIRM at the end", ErrForbidden, name)
		}
		args = args[:len(args)-1]
	}
	values := make([]any, len(args))
	for i, a := range args {
		values[i] = a
	}
	reply, err := c.rdb.Do(ctx, values...).Result()
	if err != nil && !errors.Is(err, redisNil) {
		return "", fmt.Errorf("%w: %s", ErrCommand, err.Error())
	}
	return Format(reply), nil
}

// ErrCommand wraps an error the server returned for a command; its text is
// meant for the user.
var ErrCommand = errors.New("server error")

// Format prints a reply like redis-cli does.
func Format(reply any) string {
	var b strings.Builder
	format(&b, reply, 0)
	return strings.TrimRight(b.String(), "\n")
}

func format(b *strings.Builder, reply any, depth int) {
	indent := strings.Repeat("   ", depth)
	switch v := reply.(type) {
	case nil:
		b.WriteString("(nil)\n")
	case string:
		b.WriteString(strconv.Quote(v) + "\n")
	case int64:
		b.WriteString("(integer) " + strconv.FormatInt(v, 10) + "\n")
	case float64:
		b.WriteString("(double) " + strconv.FormatFloat(v, 'g', -1, 64) + "\n")
	case bool:
		b.WriteString("(boolean) " + strconv.FormatBool(v) + "\n")
	case []any:
		if len(v) == 0 {
			b.WriteString("(empty array)\n")
			return
		}
		for i, item := range v {
			label := fmt.Sprintf("%d) ", i+1)
			if i > 0 {
				b.WriteString(indent)
			}
			b.WriteString(label)
			sub := &strings.Builder{}
			format(sub, item, depth+1)
			b.WriteString(sub.String())
		}
	case map[any]any:
		if len(v) == 0 {
			b.WriteString("(empty map)\n")
			return
		}
		keys := make([]string, 0, len(v))
		byKey := map[string]any{}
		for k, val := range v {
			name := fmt.Sprint(k)
			keys = append(keys, name)
			byKey[name] = val
		}
		sortStrings(keys)
		for i, k := range keys {
			if i > 0 {
				b.WriteString(indent)
			}
			b.WriteString(strconv.Quote(k) + " => ")
			sub := &strings.Builder{}
			format(sub, byKey[k], depth+1)
			b.WriteString(sub.String())
		}
	default:
		b.WriteString(fmt.Sprint(v) + "\n")
	}
}
