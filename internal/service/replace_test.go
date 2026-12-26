package service_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

func TestNothingIsOverwrittenUnasked(t *testing.T) {
	server := miniredis.RunT(t)
	pool, _, _ := managed(t)
	pool.AllowLocalFiles(t.TempDir())
	ctx := t.Context()
	for _, c := range []config.Connection{
		{Kind: config.KindLocal, Name: "files", URI: t.TempDir()},
		{Kind: config.KindRedis, Name: "keys", URI: "redis://" + server.Addr()},
	} {
		if err := pool.AddConnection(alice, c); err != nil {
			t.Fatal(err)
		}
	}
	files, keys := idOf(t, pool, alice, "files"), idOf(t, pool, alice, "keys")
	put := func(replace bool) error {
		return pool.StoragePut(ctx, files, "", "a", strings.NewReader("x"), 1, replace)
	}
	if err := put(false); err != nil {
		t.Fatal(err)
	}
	if err := put(false); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("file: %v", err)
	}
	if err := put(true); err != nil {
		t.Errorf("replace: %v", err)
	}
	if err := pool.KVCreate(ctx, keys, "k", "v", 0); err != nil {
		t.Fatal(err)
	}
	if err := pool.KVCreate(ctx, keys, "k", "other", 0); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("key: %v", err)
	}
	if got, _ := server.Get("k"); got != "v" {
		t.Errorf("key = %q", got)
	}

	pool.SetLimits(false, true)
	if err := put(true); !errors.Is(err, service.ErrNoDelete) {
		t.Errorf("no-delete replace: %v", err)
	}
	if err := pool.StoragePut(ctx, files, "", "b", strings.NewReader("x"), 1, true); err != nil {
		t.Errorf("no-delete new file: %v", err)
	}
	if err := pool.KVSetTTL(ctx, keys, "k", 1e9); !errors.Is(err, service.ErrNoDelete) {
		t.Errorf("no-delete expiry: %v", err)
	}
	for _, command := range []string{"EXPIRE k 1", "SETEX k 1 v", "SET k v EX 1", "set k v px 5"} {
		if _, err := pool.KVExec(ctx, keys, command); !errors.Is(err, service.ErrBadName) {
			t.Errorf("no-delete %s: %v", command, err)
		}
	}
	if _, err := pool.KVExec(ctx, keys, "SET k EX"); err != nil {
		t.Errorf("a value that looks like an option: %v", err)
	}
}
