package storage_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/storage"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
	"github.com/datahelmsman/datahelmsman/internal/tunnel/tunneltest"
)

func openSFTP(t *testing.T, base string) *storage.SFTP {
	t.Helper()
	server := tunneltest.Start(t, "pw")
	tun := tunnel.New(server.Config("pw"))
	t.Cleanup(func() { _ = tun.Close() })
	client, err := tun.Client(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewSFTP(client, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	return fs
}

func TestSFTPBrowsesAndChangesFiles(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "b.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	fs := openSFTP(t, base)
	ctx := t.Context()

	entries, err := fs.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name != "docs" || !entries[0].Dir || entries[1].Name != "b.txt" || entries[1].Size != 5 {
		t.Fatalf("List = %+v", entries)
	}

	r, size, err := fs.Open(ctx, "b.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	_ = r.Close()
	if string(data) != "hello" || size != 5 {
		t.Fatalf("Open = %q, %d", data, size)
	}

	if err := fs.Put(ctx, "docs/new.txt", bytes.NewReader([]byte("fresh")), 5, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(base, "docs", "new.txt")); string(got) != "fresh" {
		t.Fatalf("uploaded file = %q", got)
	}
	if err := fs.Put(ctx, "docs/new.txt", bytes.NewReader([]byte("again")), 5, true); err != nil { // replaces
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(base, "docs", "new.txt")); string(got) != "again" {
		t.Fatalf("replaced file = %q", got)
	}
	leftovers, _ := filepath.Glob(filepath.Join(base, "docs", "*.datahelmsman-part"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary upload file left behind: %v", leftovers)
	}

	if err := fs.Mkdir(ctx, "docs/sub"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Mkdir(ctx, "docs/sub"); !errors.Is(err, storage.ErrExists) {
		t.Fatalf("second Mkdir = %v, want ErrExists", err)
	}
	if err := fs.Rename(ctx, "docs/new.txt", "docs/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Rename(ctx, "docs/renamed.txt", "b.txt"); !errors.Is(err, storage.ErrExists) {
		t.Fatalf("rename onto existing = %v, want ErrExists", err)
	}
	if err := fs.Remove(ctx, "docs"); err != nil { // recursive
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "docs")); !os.IsNotExist(err) {
		t.Fatalf("docs still exists: %v", err)
	}
	if _, err := fs.List(ctx, "docs"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("List of removed dir = %v, want ErrNotFound", err)
	}
	if err := fs.Remove(ctx, ""); !errors.Is(err, storage.ErrBadPath) {
		t.Fatalf("Remove(root) = %v", err)
	}
}

func TestCleanKeepsPathsInsideTheRoot(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "a/b": "a/b", "/a//b/": "a/b", "./a": "a"} {
		if got, err := storage.Clean(in); err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "a/../b", "../x", "a\\b", "a\x00b"} {
		if _, err := storage.Clean(in); err == nil {
			t.Errorf("Clean(%q) accepted", in)
		}
	}
	if err := storage.ValidName("a/b"); err == nil {
		t.Error("name with slash accepted")
	}
}
