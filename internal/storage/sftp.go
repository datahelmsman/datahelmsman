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

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SFTP browses a directory tree on an SSH server. It is what SSHFS shows,
// without mounting anything.
type SFTP struct {
	client *sftp.Client
	base   string
	// closeSSH releases the SSH connection when the SFTP session owns it.
	closeSSH func() error
}

// NewSFTP starts an SFTP session on an open SSH connection. base is the
// directory that becomes the root of the browser ("" means the login
// directory). closeSSH, when not nil, runs on Close.
func NewSFTP(conn *ssh.Client, base string, closeSSH func() error) (*SFTP, error) {
	client, err := sftp.NewClient(conn)
	if err != nil {
		return nil, fmt.Errorf("start sftp: %w", err)
	}
	if base == "" {
		if base, err = client.Getwd(); err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("sftp working directory: %w", err)
		}
	}
	return &SFTP{client: client, base: path.Clean(base), closeSSH: closeSSH}, nil
}

func (s *SFTP) abs(p string) string {
	if p == "" {
		return s.base
	}
	return path.Join(s.base, p)
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	}
	return err
}

// List implements FS.
func (s *SFTP) List(_ context.Context, dir string) ([]Entry, error) {
	infos, err := s.client.ReadDir(s.abs(dir))
	if err != nil {
		return nil, mapErr(err)
	}
	entries := make([]Entry, 0, len(infos))
	for _, info := range infos {
		isDir := info.IsDir()
		if info.Mode()&os.ModeSymlink != 0 { // follow links to directories
			if target, err := s.client.Stat(path.Join(s.abs(dir), info.Name())); err == nil {
				isDir = target.IsDir()
				info = target
			}
		}
		entries = append(entries, Entry{Name: info.Name(), Dir: isDir, Size: info.Size(), Modified: info.ModTime()})
	}
	Sort(entries)
	return entries, nil
}

// Open implements FS.
func (s *SFTP) Open(_ context.Context, file string) (io.ReadCloser, int64, error) {
	handle, err := s.client.Open(s.abs(file))
	if err != nil {
		return nil, 0, mapErr(err)
	}
	info, err := handle.Stat()
	if err != nil {
		_ = handle.Close()
		return nil, 0, mapErr(err)
	}
	if info.IsDir() {
		_ = handle.Close()
		return nil, 0, fmt.Errorf("%w: %q is a directory", ErrBadPath, file)
	}
	return handle, info.Size(), nil
}

// Put implements FS. The data goes to a temporary name first, so a failed
// upload never leaves a truncated file under the real name.
func (s *SFTP) Put(_ context.Context, file string, r io.Reader, _ int64, replace bool) (err error) {
	target := s.abs(file)
	if _, statErr := s.client.Lstat(target); statErr == nil && !replace {
		return ErrExists
	}
	temp := target + "." + rand.Text() + ".datahelmsman-part"
	handle, err := s.client.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return mapErr(err)
	}
	defer func() {
		if err != nil {
			_ = handle.Close()
			_ = s.client.Remove(temp)
		}
	}()
	if _, err = io.Copy(handle, r); err != nil {
		return fmt.Errorf("write %q: %w", file, err)
	}
	if err = handle.Close(); err != nil {
		return fmt.Errorf("write %q: %w", file, err)
	}
	if !replace {
		return s.moveNew(temp, target)
	}
	if s.client.PosixRename(temp, target) == nil {
		return nil
	}
	return s.swap(temp, target)
}

// moveNew gives temp the name target unless that is taken. A hard link fails
// then on every server; a plain rename replaces on some.
func (s *SFTP) moveNew(temp, target string) error {
	if s.client.Link(temp, target) == nil {
		return mapErr(s.client.Remove(temp))
	}
	// Taken, or a server without hard links.
	if _, err := s.client.Lstat(target); err == nil {
		return ErrExists
	}
	return mapErr(s.client.Rename(temp, target))
}

// swap replaces target on servers without the POSIX rename extension. The old
// file is set aside, not removed, until the new one has its name.
func (s *SFTP) swap(temp, target string) error {
	old := ""
	if _, err := s.client.Lstat(target); err == nil {
		old = target + "." + rand.Text() + ".datahelmsman-old"
		if err := s.client.Rename(target, old); err != nil {
			return mapErr(err)
		}
	}
	if err := s.client.Rename(temp, target); err != nil {
		if old != "" {
			if back := s.client.Rename(old, target); back != nil {
				return fmt.Errorf("replace failed, the previous file is now %q: %w", old, errors.Join(err, back))
			}
		}
		return mapErr(err)
	}
	if old != "" {
		return mapErr(s.client.Remove(old))
	}
	return nil
}

// Mkdir implements FS.
func (s *SFTP) Mkdir(_ context.Context, dir string) error {
	if dir == "" {
		return ErrBadPath
	}
	if _, err := s.client.Stat(s.abs(dir)); err == nil {
		return ErrExists
	}
	return mapErr(s.client.Mkdir(s.abs(dir)))
}

// RemoveFile implements FS. The protocol's remove refuses a directory with
// content.
func (s *SFTP) RemoveFile(_ context.Context, file string) error {
	if file == "" {
		return ErrBadPath
	}
	return mapErr(s.client.Remove(s.abs(file)))
}

// Remove implements FS.
func (s *SFTP) Remove(_ context.Context, p string) error {
	if p == "" {
		return ErrBadPath
	}
	info, err := s.client.Lstat(s.abs(p))
	if err != nil {
		return mapErr(err)
	}
	if info.IsDir() {
		return mapErr(s.client.RemoveAll(s.abs(p)))
	}
	return mapErr(s.client.Remove(s.abs(p)))
}

// Rename implements FS.
func (s *SFTP) Rename(_ context.Context, from, to string) error {
	if from == "" || to == "" {
		return ErrBadPath
	}
	if _, err := s.client.Lstat(s.abs(to)); err == nil {
		return ErrExists
	}
	return mapErr(s.client.Rename(s.abs(from), s.abs(to)))
}

// Close implements FS.
func (s *SFTP) Close() error {
	err := s.client.Close()
	if s.closeSSH != nil {
		err = errors.Join(err, s.closeSSH())
	}
	return err
}
