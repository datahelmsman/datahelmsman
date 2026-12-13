package service_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

func TestConnectionManagement(t *testing.T) {
	store := config.NewStoreAt(filepath.Join(t.TempDir(), "connections.json"))
	pool := service.NewPool([]config.Connection{{Name: "default", URI: "mongodb://env:1"}}, 10)
	t.Cleanup(func() { _ = pool.Close(t.Context()) })
	pool.UseStore(store, "default")

	if err := pool.AddConnection(config.Connection{Name: "a", URI: "mongodb://a:1"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.AddConnection(config.Connection{Name: "a", URI: "mongodb://a:1"}); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("duplicate = %v", err)
	}
	if err := pool.AddConnection(config.Connection{Name: "b", URI: "http://x"}); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("bad uri = %v", err)
	}
	saved, _ := store.Load()
	if len(saved) != 1 || saved[0].Name != "a" {
		t.Fatalf("saved = %+v (environment connection must not be persisted)", saved)
	}

	if err := pool.UpdateConnection("a", "", true); err != nil {
		t.Fatal(err)
	}
	saved, _ = store.Load()
	if saved[0].URI != "mongodb://a:1" || !saved[0].ReadOnly {
		t.Errorf("empty uri must keep the old one: %+v", saved[0])
	}
	if err := pool.UpdateConnection("a", "mongodb://a:2", false); err != nil {
		t.Fatal(err)
	}
	if got := pool.Connections()[1]; got.URI != "mongodb://a:2" || got.ReadOnly {
		t.Errorf("connection = %+v", got)
	}
	if err := pool.UpdateConnection("a", "nonsense", false); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("bad update = %v", err)
	}
	if got := pool.Connections()[1].URI; got != "mongodb://a:2" {
		t.Errorf("failed update changed state: %q", got)
	}

	if err := pool.UpdateConnection("default", "mongodb://x:1", false); !errors.Is(err, service.ErrConnectionFixed) {
		t.Errorf("fixed update = %v", err)
	}
	if err := pool.RemoveConnection("default"); !errors.Is(err, service.ErrConnectionFixed) {
		t.Errorf("fixed remove = %v", err)
	}
	if err := pool.RemoveConnection("zzz"); !errors.Is(err, service.ErrUnknownConnection) {
		t.Errorf("unknown remove = %v", err)
	}
	if err := pool.RemoveConnection("a"); err != nil {
		t.Fatal(err)
	}
	if saved, _ := store.Load(); len(saved) != 0 || len(pool.Connections()) != 1 {
		t.Errorf("after remove: saved=%v pool=%v", saved, pool.Connections())
	}
}

func TestConnectionManagementWithoutStore(t *testing.T) {
	pool := service.NewPool(nil, 10)
	t.Cleanup(func() { _ = pool.Close(t.Context()) })
	if err := pool.AddConnection(config.Connection{Name: "a", URI: "mongodb://a:1"}); !errors.Is(err, service.ErrNoStore) {
		t.Errorf("err = %v", err)
	}
	if len(pool.Connections()) != 0 {
		t.Error("connection added although it could not be saved")
	}
}
