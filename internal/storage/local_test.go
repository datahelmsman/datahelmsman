package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func names(t *testing.T, l *Local, dir string) string {
	t.Helper()
	entries, err := l.List(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return strings.Join(out, ",")
}

func openLocal(t *testing.T, base string, protected ...string) *Local {
	t.Helper()
	l, err := NewLocal(base, protected...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("broken") }

func TestLocalReadsAndWrites(t *testing.T) {
	base := t.TempDir()
	l, ctx := openLocal(t, base), context.Background()
	if err := l.Mkdir(ctx, "sub"); err != nil {
		t.Fatal(err)
	}
	if err := l.Mkdir(ctx, "sub"); !errors.Is(err, ErrExists) {
		t.Errorf("mkdir twice: %v", err)
	}
	if err := l.Put(ctx, "sub/a.txt", strings.NewReader("one"), 3, true); err != nil {
		t.Fatal(err)
	}
	r, size, err := l.Open(ctx, "sub/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	_ = r.Close()
	if string(data) != "one" || size != 3 {
		t.Errorf("read %q %d", data, size)
	}
	if got := names(t, l, ""); got != "sub" {
		t.Errorf("root = %s", got)
	}

	// A failed write leaves the old file and no leftovers.
	if err := l.Put(ctx, "sub/a.txt", io.MultiReader(strings.NewReader("tw"), failing{}), -1, true); err == nil {
		t.Fatal("broken upload accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.Put(cancelled, "sub/a.txt", strings.NewReader("three"), 5, true); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if got := read(t, filepath.Join(base, "sub", "a.txt")); got != "one" || names(t, l, "sub") != "a.txt" {
		t.Errorf("after failures: %q, %s", got, names(t, l, "sub"))
	}

	write(t, filepath.Join(base, "b.txt"), "keep")
	if err := l.Rename(ctx, "sub/a.txt", "b.txt"); !errors.Is(err, ErrExists) {
		t.Errorf("rename onto a file: %v", err)
	}
	if err := l.Rename(ctx, "sub/a.txt", "sub/c.txt"); err != nil {
		t.Fatal(err)
	}
	if err := l.Remove(ctx, ""); !errors.Is(err, ErrBadPath) {
		t.Errorf("remove the root: %v", err)
	}
	if err := l.Remove(ctx, "sub"); err != nil {
		t.Fatal(err)
	}
	if err := l.Remove(ctx, "sub"); !errors.Is(err, ErrNotFound) {
		t.Errorf("remove twice: %v", err)
	}
}

func TestLocalStaysInItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges")
	}
	top := t.TempDir()
	base, outside := filepath.Join(top, "base"), filepath.Join(top, "outside")
	write(t, filepath.Join(base, "in"), "in")
	write(t, filepath.Join(outside, "secret"), "secret")
	for name, target := range map[string]string{"absolute": outside, "relative": "../outside"} {
		if err := os.Symlink(target, filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}
	l, ctx := openLocal(t, base), context.Background()
	for _, link := range []string{"absolute", "relative"} {
		if _, _, err := l.Open(ctx, link+"/secret"); err == nil {
			t.Errorf("%s: read outside", link)
		}
		if _, err := l.List(ctx, link); err == nil {
			t.Errorf("%s: listed outside", link)
		}
		if err := l.Put(ctx, link+"/secret", strings.NewReader("x"), 1, true); err == nil {
			t.Errorf("%s: wrote outside", link)
		}
		if err := l.Remove(ctx, link+"/secret"); err == nil {
			t.Errorf("%s: removed outside", link)
		}
		// Removing the link itself leaves its target.
		if err := l.Remove(ctx, link); err != nil {
			t.Errorf("remove link %s: %v", link, err)
		}
	}
	if got := read(t, filepath.Join(outside, "secret")); got != "secret" {
		t.Errorf("outside = %q", got)
	}
}

func TestLocalKeepsOwnDataOutOfReach(t *testing.T) {
	home := t.TempDir()
	own := filepath.Join(home, ".config", "datahelmsman")
	write(t, filepath.Join(own, "secret.key"), "key")
	l, ctx := openLocal(t, home, own), context.Background()

	if got := names(t, l, ".config"); got != "" {
		t.Errorf("listed %s", got)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(".config/datahelmsman", filepath.Join(home, "shortcut")); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{".config/datahelmsman", "shortcut"} {
		if dir == "shortcut" && runtime.GOOS == "windows" {
			continue
		}
		if _, _, err := l.Open(ctx, dir+"/secret.key"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: read: %v", dir, err)
		}
		if err := l.Put(ctx, dir+"/secret.key", strings.NewReader("x"), 1, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: write: %v", dir, err)
		}
		if err := l.Put(ctx, dir+"/new", strings.NewReader("x"), 1, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: create: %v", dir, err)
		}
	}
	// Neither the directory nor one above it can be moved or removed.
	for _, p := range []string{".config/datahelmsman", ".config"} {
		if err := l.Remove(ctx, p); err == nil {
			t.Errorf("removed %s", p)
		}
		if err := l.Rename(ctx, p, "moved"); err == nil {
			t.Errorf("moved %s", p)
		}
	}
	if got := read(t, filepath.Join(own, "secret.key")); got != "key" {
		t.Errorf("key = %q", got)
	}
	for _, base := range []string{own, filepath.Join(own, ".")} {
		if _, err := NewLocal(base, own); err == nil {
			t.Errorf("opened %s", base)
		}
	}
}
