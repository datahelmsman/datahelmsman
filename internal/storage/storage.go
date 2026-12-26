// Package storage browses file-like storage: S3-compatible object stores and
// SFTP servers. Both sit behind one small interface so the web layer shows
// them the same way. Paths are slash separated, relative and never contain
// "." or ".." parts; the empty path is the root.
package storage

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"
)

var (
	// ErrNotFound reports a missing file or directory.
	ErrNotFound = errors.New("not found")
	// ErrExists reports that the target already exists.
	ErrExists = errors.New("already exists")
	// ErrBadPath reports a path that is empty where a name is needed, or has
	// forbidden parts.
	ErrBadPath = errors.New("invalid path")
	// ErrUnsupported reports an operation the backend cannot do.
	ErrUnsupported = errors.New("not supported by this storage")
)

// Entry is a file or a directory (S3: a bucket or a key prefix).
type Entry struct {
	Name     string
	Dir      bool
	Size     int64
	Modified time.Time
}

// FS is a connected storage. Every method takes a path as cleaned by Clean.
type FS interface {
	// List returns the direct children of dir, directories first, then by name.
	List(ctx context.Context, dir string) ([]Entry, error)
	// Open streams a file and reports its size; the caller closes it.
	Open(ctx context.Context, file string) (io.ReadCloser, int64, error)
	// Put writes a file; size is -1 when unknown. Without replace an existing
	// file is left as it is and the result is ErrExists, also when it appeared
	// while the data was on its way.
	Put(ctx context.Context, file string, r io.Reader, size int64, replace bool) error
	// Mkdir creates a directory (S3: a bucket at the root, else a prefix).
	Mkdir(ctx context.Context, dir string) error
	// Remove deletes a file, or a directory with everything below it.
	Remove(ctx context.Context, p string) error
	// RemoveFile deletes one file and never the content of a directory, also
	// when a directory took the file's place in the meantime.
	RemoveFile(ctx context.Context, file string) error
	// Rename moves a file or directory.
	Rename(ctx context.Context, from, to string) error
	// Close releases the connection.
	Close() error
}

// Clean turns user input into a path inside the storage: no leading slash, no
// "." or ".." parts, no NUL. It rejects what would leave the root.
func Clean(p string) (string, error) {
	if strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return "", ErrBadPath
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", ErrBadPath
		}
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+p), "/")
	return cleaned, nil
}

// Join appends a name to a directory.
func Join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// Parent returns the directory above p ("" for top-level entries).
func Parent(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

// Base returns the last part of p.
func Base(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// ValidName checks one entry name typed by the user.
func ValidName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || strings.TrimSpace(name) == "" {
		return ErrBadPath
	}
	return nil
}

// Sort puts directories first, then orders by name.
func Sort(entries []Entry) {
	for i := 1; i < len(entries); i++ {
		for j := i; j > 0 && less(entries[j], entries[j-1]); j-- {
			entries[j], entries[j-1] = entries[j-1], entries[j]
		}
	}
}

func less(a, b Entry) bool {
	if a.Dir != b.Dir {
		return a.Dir
	}
	return strings.ToLower(a.Name) < strings.ToLower(b.Name)
}
