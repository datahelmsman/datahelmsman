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
	return openCached(ctx, p, id, p.storages,
		func(c config.Connection) error {
			if !config.IsStorage(c.Kind) {
				return fmt.Errorf("%w: %q is not a storage connection", ErrWrongKind, c.Name)
			}
			return nil
		},
		p.openStorage,
		func(fs storage.FS) { _ = fs.Close() })
}

// openStorage connects; it runs without p.mu.
func (p *Pool) openStorage(ctx context.Context, c config.Connection, dial dialFunc) (storage.FS, error) {
	switch c.Kind {
	case config.KindLocal:
		p.mu.Lock()
		allowed, ownDir := p.localFiles, p.ownDir
		p.mu.Unlock()
		if !allowed {
			return nil, ErrLocalFiles
		}
		return storage.NewLocal(c.URI, ownDir)
	case config.KindSFTP:
		if c.SSH == nil {
			return nil, errors.New("sftp connection without SSH settings")
		}
		client, err := p.tunnelFor(c.ID).Client(ctx)
		if err != nil {
			return nil, err
		}
		return storage.NewSFTP(client, normalizeBase(c.URI), nil)
	case config.KindS3:
		cfg, err := storage.ParseS3(c.URI)
		if err != nil {
			return nil, err
		}
		s3, err := storage.NewS3(cfg, dial)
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
	if err := p.mayWrite(id); err != nil {
		return nil, err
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

// StoragePut writes a file into dir. An existing file is only replaced on
// request, and never under no-delete.
func (p *Pool) StoragePut(ctx context.Context, conn, dir, name string, r io.Reader, size int64, replace bool) error {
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
	allowed := replace && !p.noDeletes.Load()
	err = fs.Put(ctx, storage.Join(dir, name), r, size, allowed)
	if replace && !allowed && errors.Is(err, storage.ErrExists) {
		return fmt.Errorf("%w: %q would be replaced", ErrNoDelete, name)
	}
	return storageErr(err)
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
	if err := p.mayDelete(conn); err != nil {
		return err
	}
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

// ErrLocalFiles reports a folder connection where none are offered.
var ErrLocalFiles = errors.New("local folders are only available in the desktop app")

// AllowLocalFiles permits folder connections, for the single user of a desktop
// edition. ownDir, which holds the database and its key, stays out of reach.
func (p *Pool) AllowLocalFiles(ownDir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.localFiles, p.ownDir = true, ownDir
}

// checkLocal refuses a folder connection unless they are allowed and the
// folder exists.
func (p *Pool) checkLocal(c config.Connection) error {
	if c.EffectiveKind() != config.KindLocal {
		return nil
	}
	p.mu.Lock()
	allowed, ownDir := p.localFiles, p.ownDir
	p.mu.Unlock()
	if !allowed {
		return ErrLocalFiles
	}
	folder, err := storage.NewLocal(c.URI, ownDir)
	if err != nil {
		return err
	}
	return folder.Close()
}
