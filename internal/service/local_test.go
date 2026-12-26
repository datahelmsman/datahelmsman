package service_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

func TestLocalFoldersOnlyOnTheDesktop(t *testing.T) {
	pool, _, _ := managed(t)
	ctx := t.Context()
	folder := config.Connection{Kind: config.KindLocal, Name: "data", URI: t.TempDir()}
	if err := pool.AddConnection(alice, folder); !errors.Is(err, service.ErrLocalFiles) {
		t.Fatalf("server accepted a folder: %v", err)
	}
	pool.AllowLocalFiles(t.TempDir())
	for _, bad := range []string{"relative", "/no/such/folder"} {
		c := folder
		c.URI = bad
		if err := pool.AddConnection(alice, c); !errors.Is(err, service.ErrBadConnection) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if err := pool.AddConnection(alice, folder); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "data")
	if err := pool.StoragePut(ctx, id, "", "a.txt", strings.NewReader("x"), 1, false); err != nil {
		t.Fatal(err)
	}
	if entries, err := pool.StorageList(ctx, id, ""); err != nil || len(entries) != 1 {
		t.Fatalf("list: %v %v", entries, err)
	}
	pool.SetLimits(false, true)
	if err := pool.StorageRemove(ctx, id, "a.txt"); !errors.Is(err, service.ErrNoDelete) {
		t.Errorf("no-delete: %v", err)
	}
}
