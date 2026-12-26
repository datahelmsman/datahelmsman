package storage_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/storage"
)

func write(t *testing.T, fs storage.FS, file, body string) {
	t.Helper()
	if err := fs.Put(t.Context(), file, strings.NewReader(body), int64(len(body)), true); err != nil {
		t.Fatal(err)
	}
}

func localFS(t *testing.T) *storage.Local {
	t.Helper()
	fs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	return fs
}

// Every backend serves as source and target of every other.
func TestCopyBetweenStorages(t *testing.T) {
	backends := map[string]func(t *testing.T) (fs storage.FS, root string){
		"local": func(t *testing.T) (storage.FS, string) { return localFS(t), "" },
		"sftp":  func(t *testing.T) (storage.FS, string) { return openSFTP(t, t.TempDir()), "" },
		"s3":    func(t *testing.T) (storage.FS, string) { return fakeS3(t, ""), "bucket" },
	}
	big := strings.Repeat("0123456789", 300_000)
	for from, openSource := range backends {
		for to, openTarget := range backends {
			t.Run(from+" to "+to, func(t *testing.T) {
				ctx := t.Context()
				src, srcRoot := openSource(t)
				dst, dstRoot := openTarget(t)
				for fs, root := range map[storage.FS]string{src: srcRoot, dst: dstRoot} {
					if root != "" {
						if err := fs.Mkdir(ctx, root); err != nil {
							t.Fatal(err)
						}
					}
				}
				tree := storage.Join(srcRoot, "tree")
				for _, dir := range []string{tree, tree + "/sub", tree + "/empty"} {
					if err := src.Mkdir(ctx, dir); err != nil {
						t.Fatal(err)
					}
				}
				write(t, src, tree+"/a", "one")
				write(t, src, tree+"/sub/big", big)

				into := storage.Join(dstRoot, "new/place")
				options := storage.CopyOptions{ImplicitDirs: to == "s3"}
				if err := storage.Copy(ctx, src, tree, dst, into, options); err != nil {
					t.Fatal(err)
				}
				if got := content(t, dst, into+"/tree/a"); got != "one" {
					t.Errorf("a = %q", got)
				}
				if got := content(t, dst, into+"/tree/sub/big"); got != big {
					t.Errorf("big has %d bytes", len(got))
				}
				if entry, err := storage.Stat(ctx, dst, into+"/tree/empty"); err != nil || !entry.Dir {
					t.Errorf("empty folder: %+v %v", entry, err)
				}

				// One existing file stops everything.
				write(t, dst, into+"/tree/a", "mine")
				write(t, src, tree+"/0-new", "new")
				if err := storage.Copy(ctx, src, tree, dst, into, options); !errors.Is(err, storage.ErrExists) {
					t.Errorf("second copy: %v", err)
				}
				if _, err := storage.Stat(ctx, dst, into+"/tree/0-new"); !errors.Is(err, storage.ErrNotFound) {
					t.Errorf("something was copied: %v", err)
				}
				if got := content(t, dst, into+"/tree/a"); got != "mine" {
					t.Errorf("a = %q", got)
				}
				options.Replace = true
				if err := storage.Copy(ctx, src, tree, dst, into, options); err != nil {
					t.Fatal(err)
				}
				if got := content(t, dst, into+"/tree/a"); got != "one" {
					t.Errorf("replaced a = %q", got)
				}

				// A single file.
				if err := storage.Copy(ctx, src, tree+"/a", dst, into, options); err != nil {
					t.Fatal(err)
				}
				if got := content(t, dst, into+"/a"); got != "one" {
					t.Errorf("single = %q", got)
				}
			})
		}
	}
}

// odd is a source that lists or delivers something it should not.
type odd struct {
	storage.FS
	name, body string
	size       int64
}

func (o odd) List(_ context.Context, dir string) ([]storage.Entry, error) {
	if dir != "" {
		return nil, nil
	}
	return []storage.Entry{{Name: o.name}}, nil
}

func (o odd) Open(context.Context, string) (io.ReadCloser, int64, error) {
	return io.NopCloser(strings.NewReader(o.body)), o.size, nil
}

func TestCopyRefusesBadSources(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	dst, err := storage.NewLocal(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dst.Close() })
	options := storage.CopyOptions{Replace: true}

	for _, name := range []string{"..", "", `..\x`, "a/b"} {
		if err := storage.Copy(t.Context(), odd{name: name}, "", dst, "", options); !errors.Is(err, storage.ErrBadPath) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	// A source that ends early keeps the old file.
	write(t, dst, "f", "good")
	err = storage.Copy(t.Context(), odd{name: "f", body: "ha", size: 4}, "f", dst, "", options)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("cut short: %v", err)
	}
	if got := content(t, dst, "f"); got != "good" {
		t.Errorf("f = %q", got)
	}
}

func TestCopyStops(t *testing.T) {
	src, dst := localFS(t), localFS(t)
	write(t, src, "f", strings.Repeat("x", 4<<20))
	ctx, cancel := context.WithCancel(t.Context())
	err := storage.Copy(ctx, src, "f", dst, "", storage.CopyOptions{
		Progress: func(int, int, string, int64, int64) { cancel() },
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
	if entries, _ := dst.List(t.Context(), ""); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}
