package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/datahelmsman/datahelmsman/internal/mongo"
	"github.com/datahelmsman/datahelmsman/internal/tasks"
)

// CopyRequest describes copying a database or one collection between
// connections (or within one connection to a different database).
type CopyRequest struct {
	SourceConn, SourceDB string
	// Collection selects one collection; empty copies the whole database.
	Collection       string
	DestConn, DestDB string
	// Overwrite allows replacing existing destination collections of the
	// same name. Without it an existing collection aborts the copy.
	Overwrite bool
	// Owner is the user id the task is recorded for.
	Owner string
}

// StartCopy validates the request and starts the copy in the background. The
// returned id identifies the task in Tasks. Documents are copied as raw BSON.
func (p *Pool) StartCopy(ctx context.Context, request CopyRequest) (int, error) {
	if err := ValidateDatabaseName(request.DestDB); err != nil {
		return 0, err
	}
	if err := p.mayWrite(request.DestConn); err != nil {
		return 0, err
	}
	source, err := p.client(ctx, request.SourceConn)
	if err != nil {
		return 0, err
	}
	destination, err := p.writeClient(ctx, request.DestConn)
	if err != nil {
		return 0, err
	}
	if p.sameServer(request.SourceConn, request.DestConn) && request.SourceDB == request.DestDB {
		// The copy drops the destination collection first; with the same
		// source that would destroy the data being copied.
		return 0, fmt.Errorf("%w: choose a different database or connection", ErrSameTarget)
	}

	var names []string
	if request.Collection != "" {
		if err := requireCollection(ctx, source, request.SourceDB, request.Collection); err != nil {
			return 0, err
		}
		names = []string{request.Collection}
	} else if names, err = collectionsOf(ctx, source, request.SourceDB); err != nil {
		return 0, err
	}

	replace := request.Overwrite && !p.noDeletes.Load()
	if !replace {
		existing, err := destination.ListCollections(ctx, request.DestDB)
		if err != nil {
			return 0, err
		}
		var clashes []string
		for _, name := range names {
			if slices.Contains(existing, name) {
				clashes = append(clashes, name)
			}
		}
		switch {
		case len(clashes) == 0:
		case request.Overwrite:
			return 0, fmt.Errorf("%w: %v in %q would be replaced", ErrNoDelete, clashes, request.DestDB)
		default:
			return 0, fmt.Errorf("%w: %v in %q (tick overwrite to replace)", ErrAlreadyExists, clashes, request.DestDB)
		}
	}

	from, to := p.ConnectionName(request.SourceConn), p.ConnectionName(request.DestConn)
	description := fmt.Sprintf("Copy %s.%s to %s.%s", from, request.SourceDB, to, request.DestDB)
	if request.Collection != "" {
		description = fmt.Sprintf("Copy %s.%s.%s to %s.%s", from, request.SourceDB, request.Collection, to, request.DestDB)
	}
	// Counted under the lock Close takes, so a worker cannot start after
	// Close began waiting for them.
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, ErrPoolClosed
	}
	p.workers.Add(1)
	p.mu.Unlock()
	id, progress := p.tasks.Start(description)
	p.tasks.SetOwner(id, request.Owner)
	taskCtx, cancel := context.WithCancel(p.background)
	p.tasks.RegisterCancel(id, cancel)
	go func() {
		defer p.workers.Done()
		defer cancel()
		p.tasks.Finish(id, runCopy(taskCtx, source, destination, request, names, replace, id, p.tasks, progress))
	}()
	return id, nil
}

func runCopy(ctx context.Context, source, destination *mongo.Client, request CopyRequest, names []string, replace bool, id int, registry *tasks.Registry, progress tasks.Progress) error {
	for _, name := range names {
		registry.Update(id, name, 0, -1)
		if err := mongo.CopyCollection(ctx, source, destination, request.SourceDB, request.DestDB, name, replace, progress); err != nil {
			return err
		}
	}
	return nil
}

// Tasks returns the principal's background tasks (an admin sees all),
// newest first.
func (p *Pool) Tasks(pr Principal) []tasks.Task {
	all := p.tasks.Snapshot()
	if pr.Admin {
		return all
	}
	return slices.DeleteFunc(all, func(t tasks.Task) bool { return t.Owner != pr.ID })
}

// CancelTask aborts a running task of the principal (or any task, for an
// admin) and reports whether it was running.
func (p *Pool) CancelTask(pr Principal, id int) bool {
	if !slices.ContainsFunc(p.Tasks(pr), func(t tasks.Task) bool { return t.ID == id }) {
		return false
	}
	return p.tasks.Cancel(id)
}
