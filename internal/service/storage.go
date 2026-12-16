package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/storage"
)

// ErrStorageNotFound reports a missing file or directory in a storage.
var ErrStorageNotFound = errors.New("file or directory not found")

// storageFS returns the open storage of a connection, opening it on first use.
func (p *Pool) storageFS(ctx context.Context, id string) (storage.FS, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if fs, ok := p.storages[id]; ok {
		return fs, nil
	}
	for _, c := range p.connections {
		if c.ID != id {
			continue
		}
		if !config.IsStorage(c.Kind) {
			return nil, fmt.Errorf("%w: %q is not a storage connection", ErrWrongKind, c.Name)
		}
		fs, err := p.openStorage(ctx, c)
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", c.Name, err)
		}
		p.storages[id] = fs
		return fs, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownConnection, id)
}

// openStorage connects; the caller holds p.mu.
func (p *Pool) openStorage(ctx context.Context, c config.Connection) (storage.FS, error) {
	switch c.Kind {
	case config.KindSFTP:
		if c.SSH == nil {
			return nil, errors.New("sftp connection without SSH settings")
		}
		p.dialer(c) // makes sure the tunnel exists
		client, err := p.tunnels[c.ID].Client(ctx)
		if err != nil {
			return nil, err
		}
		return storage.NewSFTP(client, normalizeBase(c.URI), nil)
	case config.KindS3:
		cfg, err := storage.ParseS3(c.URI)
		if err != nil {
			return nil, err
		}
		s3, err := storage.NewS3(cfg, p.dialer(c))
		if err != nil {
			return nil, err
		}
		pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := s3.Ping(pingCtx); err != nil {
			return nil, err
		}
		return s3, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrWrongKind, c.Kind)
}

// normalizeBase maps "." (the login directory) to the empty base.
func normalizeBase(base string) string {
	if base == "." {
		return ""
	}
	return base
}

// storageWrite returns the storage of a connection that may be written to.
func (p *Pool) storageWrite(ctx context.Context, id string) (storage.FS, error) {
	c := p.connection(id)
	if c.ID != "" && c.ReadOnly {
		return nil, fmt.Errorf("%w: %q", ErrReadOnlyConnection, c.Name)
	}
	return p.storageFS(ctx, id)
}

func storagePath(raw string) (string, error) {
	cleaned, err := storage.Clean(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return cleaned, nil
}

func storageErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrStorageNotFound, err)
	case errors.Is(err, storage.ErrExists):
		return fmt.Errorf("%w: %w", ErrAlreadyExists, err)
	case errors.Is(err, storage.ErrBadPath), errors.Is(err, storage.ErrUnsupported):
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return err
}

// StorageList lists a directory of a storage connection.
func (p *Pool) StorageList(ctx context.Context, conn, dir string) ([]storage.Entry, error) {
	dir, err := storagePath(dir)
	if err != nil {
		return nil, err
	}
	fs, err := p.storageFS(ctx, conn)
	if err != nil {
		return nil, err
	}
	entries, err := fs.List(ctx, dir)
	return entries, storageErr(err)
}

// StorageOpen streams a file; the caller closes the reader.
func (p *Pool) StorageOpen(ctx context.Context, conn, file string) (io.ReadCloser, int64, error) {
	file, err := storagePath(file)
	if err != nil {
		return nil, 0, err
	}
	fs, err := p.storageFS(ctx, conn)
	if err != nil {
		return nil, 0, err
	}
	r, size, err := fs.Open(ctx, file)
	return r, size, storageErr(err)
}

// StoragePut writes a file into dir.
func (p *Pool) StoragePut(ctx context.Context, conn, dir, name string, r io.Reader, size int64) error {
	dir, err := storagePath(dir)
	if err != nil {
		return err
	}
	if err := storage.ValidName(name); err != nil {
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	fs, err := p.storageWrite(ctx, conn)
	if err != nil {
		return err
	}
	return storageErr(fs.Put(ctx, storage.Join(dir, name), r, size))
}

// StorageMkdir creates a directory called name inside dir.
func (p *Pool) StorageMkdir(ctx context.Context, conn, dir, name string) error {
	dir, err := storagePath(dir)
	if err != nil {
		return err
	}
	if err := storage.ValidName(name); err != nil {
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	fs, err := p.storageWrite(ctx, conn)
	if err != nil {
		return err
	}
	return storageErr(fs.Mkdir(ctx, storage.Join(dir, name)))
}

// StorageRemove deletes a file or a directory with its contents.
func (p *Pool) StorageRemove(ctx context.Context, conn, target string) error {
	target, err := storagePath(target)
	if err != nil {
		return err
	}
	fs, err := p.storageWrite(ctx, conn)
	if err != nil {
		return err
	}
	return storageErr(fs.Remove(ctx, target))
}

// StorageRename renames an entry inside its directory.
func (p *Pool) StorageRename(ctx context.Context, conn, target, name string) error {
	target, err := storagePath(target)
	if err != nil {
		return err
	}
	if err := storage.ValidName(name); err != nil {
		return fmt.Errorf("%w: %w", ErrBadName, err)
	}
	fs, err := p.storageWrite(ctx, conn)
	if err != nil {
		return err
	}
	return storageErr(fs.Rename(ctx, target, storage.Join(storage.Parent(target), name)))
}
