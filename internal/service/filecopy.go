package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/storage"
)

// FileCopyRequest describes copying a file or a folder between storage
// connections, or within one.
type FileCopyRequest struct {
	SourceConn, SourcePath string
	// DestDir is the folder the source arrives in.
	DestConn, DestDir string
	// Overwrite allows replacing existing files; without it one existing file
	// stops the copy before anything is written.
	Overwrite bool
	// Owner is the user id the task is recorded for.
	Owner string
}

// StartFileCopy validates the request and copies in the background. The
// returned id identifies the task in Tasks, which counts files.
func (p *Pool) StartFileCopy(ctx context.Context, request FileCopyRequest) (int, error) {
	from, err := storagePath(request.SourcePath)
	if err != nil {
		return 0, err
	}
	to, err := storagePath(request.DestDir)
	if err != nil {
		return 0, err
	}
	destination, err := p.storageWrite(ctx, request.DestConn)
	if err != nil {
		return 0, err
	}
	source, err := p.storageFS(ctx, request.SourceConn)
	if err != nil {
		return 0, err
	}
	// The same folder through two connections is harmless: files are only
	// replaced as a whole, and the source is listed before writing.
	if request.SourceConn == request.DestConn && (from == "" || to == storage.Parent(from) || to == from || strings.HasPrefix(to, from+"/")) {
		return 0, fmt.Errorf("%w: choose a folder outside of what is copied", ErrSameTarget)
	}
	target := p.connection(request.DestConn)
	implicitDirs := target.Kind == config.KindS3
	if implicitDirs && to == "" {
		cfg, err := storage.ParseS3(target.URI)
		if err != nil {
			return 0, err
		}
		if cfg.Bucket == "" {
			return 0, fmt.Errorf("%w: enter a bucket as the target folder", ErrBadName)
		}
	}
	if _, err := storage.Stat(ctx, source, from); err != nil {
		return 0, storageErr(err)
	}

	replace := request.Overwrite && !p.noDeletes.Load()
	// Counted under the lock Close takes, see StartCopy.
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, ErrPoolClosed
	}
	p.workers.Add(1)
	p.mu.Unlock()
	id, _ := p.tasks.Start(fmt.Sprintf("Copy %s:/%s to %s:/%s",
		p.ConnectionName(request.SourceConn), from, p.ConnectionName(request.DestConn), to))
	p.tasks.SetOwner(id, request.Owner)
	taskCtx, cancel := context.WithCancel(p.background)
	p.tasks.RegisterCancel(id, cancel)
	go func() {
		defer p.workers.Done()
		defer cancel()
		err := storage.Copy(taskCtx, source, from, destination, to, storage.CopyOptions{
			Replace: replace, ImplicitDirs: implicitDirs,
			Progress: func(done, files int, file string, read, size int64) {
				detail := ""
				if file != "" {
					detail = fmt.Sprintf("%s, %.1f of %.1f MB", file, float64(read)/1e6, float64(size)/1e6)
				}
				p.tasks.Update(id, detail, int64(done), int64(files))
			},
		})
		if request.Overwrite && !replace && errors.Is(err, storage.ErrExists) {
			err = fmt.Errorf("%w: %w", ErrNoDelete, err)
		}
		p.tasks.Finish(id, err)
	}()
	return id, nil
}
