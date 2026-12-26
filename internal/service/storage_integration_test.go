//go:build integration

package service_test

import (
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
)

// roundTrip writes, lists, reads, renames and deletes a file through the pool.
func storageRoundTrip(t *testing.T, kind, uri string, ssh *tunnel.Config, dir string) {
	t.Helper()
	pool, _, _ := managed(t)
	ctx := t.Context()
	if err := pool.AddConnection(alice, config.Connection{Kind: kind, Name: "store", URI: uri, SSH: ssh}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "store")
	if err := pool.Ping(ctx, id); err != nil {
		t.Fatal(err)
	}
	name := "datahelmsman-test-" + strconv.Itoa(os.Getpid()) + ".txt"
	renamed := "renamed-" + name
	_ = pool.StorageRemove(ctx, id, joinPath(dir, name))
	_ = pool.StorageRemove(ctx, id, joinPath(dir, renamed))
	if err := pool.StoragePut(ctx, id, dir, name, strings.NewReader("integration"), 11, false); err != nil {
		t.Fatal(err)
	}
	entries, err := pool.StorageList(ctx, id, dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		found = found || (e.Name == name && e.Size == 11)
	}
	if !found {
		t.Fatalf("uploaded file not listed: %+v", entries)
	}
	r, size, err := pool.StorageOpen(ctx, id, joinPath(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	_ = r.Close()
	if string(data) != "integration" || size != 11 {
		t.Fatalf("read back %q (%d)", data, size)
	}
	if err := pool.StorageRename(ctx, id, joinPath(dir, name), renamed); err != nil {
		t.Fatal(err)
	}
	if err := pool.StorageRemove(ctx, id, joinPath(dir, renamed)); err != nil {
		t.Fatal(err)
	}
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func TestSFTPServerOfTheDevStack(t *testing.T) {
	addr := os.Getenv("DATAHELMSMAN_TEST_SFTP_ADDR")
	if addr == "" {
		t.Skip("DATAHELMSMAN_TEST_SFTP_ADDR is not set")
	}
	host, portText, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portText)
	cfg := tunnel.Config{Host: host, Port: port, User: "datahelmsman", Auth: tunnel.AuthPassword, Password: "datahelmsman"}
	storageRoundTrip(t, config.KindSFTP, "upload", &cfg, "")
}

func TestS3ServerOfTheDevStack(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_S3_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_S3_URI is not set")
	}
	storageRoundTrip(t, config.KindS3, uri, nil, "demo")
}
