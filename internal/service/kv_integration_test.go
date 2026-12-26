//go:build integration

package service_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

// Redis and Valkey speak the same protocol; both run the same checks.
func TestKeyValueServers(t *testing.T) {
	for _, target := range []struct{ name, env string }{{"redis", "DATAHELMSMAN_TEST_REDIS_URI"}, {"valkey", "DATAHELMSMAN_TEST_VALKEY_URI"}} {
		t.Run(target.name, func(t *testing.T) {
			uri := os.Getenv(target.env)
			if uri == "" {
				t.Skip(target.env + " is not set")
			}
			pool, _, _ := managed(t)
			ctx := t.Context()
			if err := pool.AddConnection(alice, config.Connection{Kind: config.KindRedis, Name: "kv", URI: uri}); err != nil {
				t.Fatal(err)
			}
			if err := pool.AddConnection(alice, config.Connection{Kind: config.KindRedis, Name: "kv-ro", URI: uri, ReadOnly: true}); err != nil {
				t.Fatal(err)
			}
			id, ro := idOf(t, pool, alice, "kv"), idOf(t, pool, alice, "kv-ro")
			if err := pool.Ping(ctx, id); err != nil {
				t.Fatal(err)
			}
			const prefix = "datahelmsman-test:"
			if _, err := pool.KVDeletePrefix(ctx, id, prefix); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = pool.KVDeletePrefix(t.Context(), id, prefix) })

			if err := pool.KVSetString(ctx, id, prefix+"a:s", "hello", false); err != nil {
				t.Fatal(err)
			}
			if err := pool.KVHashSet(ctx, id, prefix+"a:h", "f", "1"); err != nil {
				t.Fatal(err)
			}
			if err := pool.KVSetTTL(ctx, id, prefix+"a:s", time.Minute); err != nil {
				t.Fatal(err)
			}
			v, err := pool.KVGet(ctx, id, prefix+"a:s")
			if err != nil || v.String != "hello" || v.TTL <= 0 {
				t.Fatalf("get = %+v, %v", v, err)
			}
			// Replacing the value keeps the expiry.
			if err := pool.KVSetString(ctx, id, prefix+"a:s", "again", true); err != nil {
				t.Fatal(err)
			}
			if v, _ = pool.KVGet(ctx, id, prefix+"a:s"); v.String != "again" || v.TTL <= 0 {
				t.Fatalf("expiry lost: %+v", v)
			}
			h, err := pool.KVGet(ctx, id, prefix+"a:h")
			if err != nil || h.Type != "hash" || len(h.Pairs) != 1 {
				t.Fatalf("hash = %+v, %v", h, err)
			}
			nodes, _, err := pool.KVTree(ctx, id, prefix)
			if err != nil || len(nodes) != 1 || nodes[0].Prefix != prefix+"a:" || nodes[0].Count != 2 {
				t.Fatalf("tree = %+v, %v", nodes, err)
			}
			keys, _, err := pool.KVScan(ctx, id, prefix+"*", 0)
			if err != nil || len(keys) != 2 {
				t.Fatalf("scan = %+v, %v", keys, err)
			}
			if out, err := pool.KVExec(ctx, id, "GET "+prefix+"a:s"); err != nil || out != `"again"` {
				t.Fatalf("exec = %q, %v", out, err)
			}

			// Read-only: reading works, changing does not, in the API and the console.
			if _, err := pool.KVGet(ctx, ro, prefix+"a:s"); err != nil {
				t.Fatal(err)
			}
			if err := pool.KVSetString(ctx, ro, prefix+"x", "y", false); !errors.Is(err, service.ErrReadOnlyConnection) {
				t.Fatalf("read-only write: %v", err)
			}
			if _, err := pool.KVExec(ctx, ro, "SET "+prefix+"x y"); !errors.Is(err, service.ErrBadName) {
				t.Fatalf("read-only console write: %v", err)
			}
			pool.SetLimits(false, true)
			if _, err := pool.KVExec(ctx, id, "DEL "+prefix+"a:s"); !errors.Is(err, service.ErrBadName) {
				t.Fatalf("no-delete console delete: %v", err)
			}
			pool.SetLimits(false, false)

			if err := pool.KVDelete(ctx, id, prefix+"a:s"); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.KVGet(ctx, id, prefix+"a:s"); !errors.Is(err, service.ErrKeyNotFound) {
				t.Fatalf("after delete: %v", err)
			}
			if n, err := pool.KVDeletePrefix(ctx, id, prefix); err != nil || n != 1 {
				t.Fatalf("delete prefix = %d, %v", n, err)
			}
		})
	}
}
