package service_test

import (
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tunnel/tunneltest"
)

func TestSFTPConnectionBrowsesFilesAndHonoursReadOnly(t *testing.T) {
	pool, _, _ := managed(t)
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "a.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := tunneltest.Start(t, "pw")
	cfg := server.Config("pw")
	cfg.HostKey = ""
	ctx := t.Context()

	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindSFTP, Name: "files", URI: base, SSH: &cfg}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "files")
	if err := pool.Ping(ctx, id); err != nil {
		t.Fatal(err)
	}
	entries, err := pool.StorageList(ctx, id, "")
	if err != nil || len(entries) != 1 || entries[0].Name != "a.txt" {
		t.Fatalf("StorageList = %+v, %v", entries, err)
	}
	if err := pool.StoragePut(ctx, id, "", "b.txt", strings.NewReader("beta"), 4, false); err != nil {
		t.Fatal(err)
	}
	r, _, err := pool.StorageOpen(ctx, id, "b.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	_ = r.Close()
	if string(data) != "beta" {
		t.Fatalf("read back %q", data)
	}

	// Names and paths cannot leave the directory.
	if err := pool.StoragePut(ctx, id, "", "../evil", strings.NewReader("x"), 1, false); !errors.Is(err, service.ErrBadName) {
		t.Errorf("upload with .. = %v", err)
	}
	if _, err := pool.StorageList(ctx, id, "../.."); !errors.Is(err, service.ErrBadName) {
		t.Errorf("list of .. = %v", err)
	}
	if _, err := pool.StorageList(ctx, id, "nope"); !errors.Is(err, service.ErrStorageNotFound) {
		t.Errorf("list of missing dir = %v", err)
	}

	// A storage is no database.
	if _, err := pool.Databases(ctx, id); !errors.Is(err, service.ErrWrongKind) {
		t.Errorf("Databases on a storage = %v, want ErrWrongKind", err)
	}
	if _, err := pool.SQLSchemas(ctx, id); !errors.Is(err, service.ErrWrongKind) {
		t.Errorf("SQLSchemas on a storage = %v, want ErrWrongKind", err)
	}

	// Read-only connections refuse every change.
	if err := pool.UpdateConnection(alice, id, "", true, false); err != nil {
		t.Fatal(err)
	}
	if err := pool.StorageRemove(ctx, id, "a.txt"); !errors.Is(err, service.ErrReadOnlyConnection) {
		t.Errorf("remove on read-only = %v", err)
	}
	if err := pool.StorageMkdir(ctx, id, "", "d"); !errors.Is(err, service.ErrReadOnlyConnection) {
		t.Errorf("mkdir on read-only = %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "a.txt")); err != nil {
		t.Errorf("file removed despite read-only: %v", err)
	}
}

func TestSFTPNeedsSSHSettings(t *testing.T) {
	pool, _, _ := managed(t)
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindSFTP, Name: "x", URI: "/srv"}); !errors.Is(err, service.ErrBadConnection) {
		t.Fatalf("sftp without ssh = %v", err)
	}
}

func TestS3ConnectionThroughAnSSHTunnel(t *testing.T) {
	pool, _, _ := managed(t)
	s3 := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(s3.Close)
	server := tunneltest.Start(t, "pw")
	cfg := server.Config("pw")
	cfg.HostKey = ""
	host := strings.TrimPrefix(s3.URL, "http://")
	ctx := t.Context()

	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindS3, Name: "obj", URI: "s3://k:s@" + host + "?secure=false", SSH: &cfg}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "obj")
	if err := pool.StorageMkdir(ctx, id, "", "bucket"); err != nil {
		t.Fatal(err)
	}
	if err := pool.StoragePut(ctx, id, "bucket", "k.txt", strings.NewReader("v"), 1, false); err != nil {
		t.Fatal(err)
	}
	entries, err := pool.StorageList(ctx, id, "bucket")
	if err != nil || len(entries) != 1 || entries[0].Name != "k.txt" {
		t.Fatalf("StorageList = %+v, %v", entries, err)
	}
	if server.Dials() == 0 {
		t.Fatal("S3 traffic did not use the SSH tunnel")
	}

	// Bad credentials in the URI are refused when saving.
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindS3, Name: "bad", URI: "http://x"}); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("bad s3 uri = %v", err)
	}
}
