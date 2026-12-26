package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// Local browses a folder of the machine DataHelmsman runs on. Every access goes
// through an os.Root, so neither a path nor a symbolic link leads out of it.
type Local struct {
	root *os.Root
	base string
	// protected are directories that stay out of reach even inside the
	// folder: DataHelmsman's own, with its database and key.
	protected []string
}

// NewLocal opens the folder base. The protected directories are hidden and
// refuse every access.
func NewLocal(base string, protected ...string) (*Local, error) {
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, mapErr(err)
	}
	l := &Local{base: resolved}
	for _, dir := range protected {
		if dir != "" {
			l.protected = append(l.protected, dir)
		}
	}
	if l.inside(resolved) {
		return nil, fmt.Errorf("%w: the folder holds DataHelmsman's own data", ErrBadPath)
	}
	if l.root, err = os.OpenRoot(resolved); err != nil {
		return nil, mapErr(err)
	}
	return l, nil
}

// inside reports whether p is a protected directory or lies below one. Files
// are compared rather than names, so letter case and links do not matter.
func (l *Local) inside(p string) bool {
	for _, dir := range l.protected {
		guarded, err := os.Stat(dir)
		if err != nil {
			continue
		}
		for current := p; ; current = filepath.Dir(current) {
			if info, err := os.Stat(current); err == nil && os.SameFile(info, guarded) {
				return true
			}
			if filepath.Dir(current) == current {
				break
			}
		}
	}
	return false
}

// holds reports whether a protected directory is p or lies below it.
func (l *Local) holds(p string) bool {
	info, err := os.Lstat(p)
	if err != nil {
		return false
	}
	for _, dir := range l.protected {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		for current := resolved; ; current = filepath.Dir(current) {
			if above, err := os.Stat(current); err == nil && os.SameFile(info, above) {
				return true
			}
			if filepath.Dir(current) == current {
				break
			}
		}
	}
	return false
}

// name turns p into a name for the root, refusing protected places.
func (l *Local) name(p string) (string, error) {
	if p == "" {
		return ".", nil
	}
	name := filepath.FromSlash(p)
	full := filepath.Join(l.base, name)
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		full = resolved
	}
	if l.inside(full) {
		return "", ErrNotFound
	}
	return name, nil
}

// entry is name for an operation on the entry itself (a link is not followed)
// and everything below it.
func (l *Local) entry(p string) (string, error) {
	if p == "" {
		return "", ErrBadPath
	}
	parent, err := l.name(Parent(p))
	if err != nil {
		return "", err
	}
	name := filepath.Join(parent, Base(p))
	if l.holds(filepath.Join(l.base, name)) {
		return "", fmt.Errorf("%w: this holds DataHelmsman's own data", ErrBadPath)
	}
	return name, nil
}

// List implements FS.
func (l *Local) List(_ context.Context, dir string) ([]Entry, error) {
	name, err := l.name(dir)
	if err != nil {
		return nil, err
	}
	handle, err := l.root.Open(name)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = handle.Close() }()
	found, err := handle.ReadDir(-1)
	if err != nil {
		return nil, mapErr(err)
	}
	entries := make([]Entry, 0, len(found))
	for _, item := range found {
		child := Join(dir, item.Name())
		if _, err := l.name(child); err != nil {
			continue
		}
		info, err := item.Info()
		if err != nil {
			continue // removed while listing
		}
		if info.Mode()&fs.ModeSymlink != 0 { // show what a link inside the folder points to
			if target, err := l.root.Stat(filepath.FromSlash(child)); err == nil {
				info = target
			}
		}
		entries = append(entries, Entry{Name: item.Name(), Dir: info.IsDir(), Size: info.Size(), Modified: info.ModTime()})
	}
	Sort(entries)
	return entries, nil
}

// Open implements FS.
func (l *Local) Open(_ context.Context, file string) (io.ReadCloser, int64, error) {
	name, err := l.name(file)
	if err != nil {
		return nil, 0, err
	}
	// Checked before opening: opening a named pipe would block.
	info, err := l.root.Stat(name)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%w: %q is not a file", ErrBadPath, file)
	}
	handle, err := l.root.Open(name)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	return handle, info.Size(), nil
}

// Put implements FS. The data goes to a temporary file that then replaces the
// target in one step, so a failure leaves the old file as it was.
func (l *Local) Put(ctx context.Context, file string, r io.Reader, _ int64, replace bool) (err error) {
	if file == "" {
		return ErrBadPath
	}
	target, err := l.name(file)
	if err != nil {
		return err
	}
	if _, statErr := l.root.Lstat(target); statErr == nil && !replace {
		return ErrExists
	}
	mode, existing := fs.FileMode(0o644), false
	switch info, statErr := l.root.Stat(target); {
	case statErr == nil && !info.Mode().IsRegular():
		return fmt.Errorf("%w: %q is not a file", ErrBadPath, file)
	case statErr == nil:
		mode, existing = info.Mode().Perm(), true
	}
	temp := filepath.Join(filepath.Dir(target), "."+rand.Text()+".datahelmsman-part")
	handle, err := l.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return mapErr(err)
	}
	defer func() {
		if err != nil {
			_ = handle.Close()
			_ = l.root.Remove(temp)
		}
	}()
	if existing { // the replacement keeps the permissions, whatever the umask
		if err = handle.Chmod(mode); err != nil {
			return mapErr(err)
		}
	}
	if _, err = io.Copy(handle, contextReader{ctx, r}); err != nil {
		return fmt.Errorf("write %q: %w", file, err)
	}
	if err = handle.Sync(); err != nil {
		return fmt.Errorf("write %q: %w", file, err)
	}
	if err = handle.Close(); err != nil {
		return fmt.Errorf("write %q: %w", file, err)
	}
	if replace {
		return mapErr(l.root.Rename(temp, target))
	}
	// A hard link fails when the target exists, which a rename does not.
	switch linkErr := l.root.Link(temp, target); {
	case linkErr == nil:
		return mapErr(l.root.Remove(temp))
	case errors.Is(linkErr, fs.ErrExist):
		return ErrExists
	}
	// No hard links on this file system: look once more, then rename.
	if _, statErr := l.root.Lstat(target); statErr == nil {
		return ErrExists
	}
	return mapErr(l.root.Rename(temp, target))
}

// contextReader stops a copy when its context ends.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Mkdir implements FS.
func (l *Local) Mkdir(_ context.Context, dir string) error {
	if dir == "" {
		return ErrBadPath
	}
	name, err := l.name(path.Clean(dir))
	if err != nil {
		return err
	}
	return mapErr(l.root.Mkdir(name, 0o755))
}

// RemoveFile implements FS. Root.Remove refuses a directory with content.
func (l *Local) RemoveFile(_ context.Context, file string) error {
	name, err := l.entry(file)
	if err != nil {
		return err
	}
	return mapErr(l.root.Remove(name))
}

// Remove implements FS. A symbolic link is removed, not what it points to.
func (l *Local) Remove(_ context.Context, p string) error {
	name, err := l.entry(p)
	if err != nil {
		return err
	}
	if _, err := l.root.Lstat(name); err != nil {
		return mapErr(err)
	}
	return mapErr(l.root.RemoveAll(name))
}

// Rename implements FS. An existing target is never replaced.
func (l *Local) Rename(_ context.Context, from, to string) error {
	source, err := l.entry(from)
	if err != nil {
		return err
	}
	target, err := l.entry(to)
	if err != nil {
		return err
	}
	switch _, err := l.root.Lstat(target); {
	case err == nil:
		return ErrExists
	case !errors.Is(err, fs.ErrNotExist):
		return mapErr(err)
	}
	return mapErr(l.root.Rename(source, target))
}

// Close implements FS.
func (l *Local) Close() error { return l.root.Close() }
