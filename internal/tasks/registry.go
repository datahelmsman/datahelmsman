// Package tasks tracks background work such as database copies: the UI reads
// task snapshots every frame while workers update progress from their own
// goroutines.
package tasks

import (
	"context"
	"errors"
	"sync"
	"time"
)

// State describes a task's lifecycle.
type State uint8

const (
	// Running means the task's work is in progress.
	Running State = iota
	// Done means the task finished successfully.
	Done
	// Failed means the task stopped with an error.
	Failed
	// Cancelled means the task was aborted by the user.
	Cancelled
)

func (s State) String() string {
	switch s {
	case Done:
		return "done"
	case Failed:
		return "failed"
	case Cancelled:
		return "cancelled"
	default:
		return "running"
	}
}

// Task is one background job and its progress. Copied and Total count
// documents; Total is negative while the amount is still unknown.
type Task struct {
	ID          int
	Description string
	// Owner is the user id that started the task.
	Owner      string
	Detail     string
	State      State
	Copied     int64
	Total      int64
	Err        string
	StartedAt  time.Time
	FinishedAt time.Time
}

// SetOwner records who started a task.
func (r *Registry) SetOwner(id int, owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for index := range r.entries {
		if r.entries[index].ID == id {
			r.entries[index].Owner = owner
		}
	}
}

// Progress reports copy progress from a worker goroutine.
type Progress func(copied, total int64)

// Registry owns the task list. All methods are safe for concurrent use.
type Registry struct {
	mu      sync.Mutex
	nextID  int
	entries []Task
	cancels map[int]context.CancelFunc
	// onUpdate runs (outside the lock) after every mutation so the window can
	// redraw; it may be nil.
	onUpdate func()
}

// NewRegistry creates an empty registry. onUpdate is invoked after each
// task change outside the registry lock.
func NewRegistry(onUpdate func()) *Registry {
	return &Registry{onUpdate: onUpdate, cancels: make(map[int]context.CancelFunc)}
}

// RegisterCancel stores the function that cancels a running task's context.
func (r *Registry) RegisterCancel(id int, cancel context.CancelFunc) {
	r.mu.Lock()
	r.cancels[id] = cancel
	r.mu.Unlock()
}

// Cancel aborts a running task. It reports whether the task was running.
func (r *Registry) Cancel(id int) bool {
	r.mu.Lock()
	cancel, runnable := r.cancels[id]
	changed := false
	for index := range r.entries {
		if r.entries[index].ID == id && r.entries[index].State == Running {
			r.entries[index].State = Cancelled
			r.entries[index].FinishedAt = time.Now()
			changed = true
		}
	}
	delete(r.cancels, id)
	onUpdate := r.onUpdate
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if changed && onUpdate != nil {
		onUpdate()
	}
	return runnable
}

// Finished tasks are kept for a while so their result can be read, but not
// forever: keep at most maxFinished, none older than keepFinished.
const (
	maxFinished  = 100
	keepFinished = time.Hour
)

// prune drops old finished tasks. The caller holds r.mu.
func (r *Registry) prune(now time.Time) {
	finished := 0
	for _, t := range r.entries {
		if t.State != Running {
			finished++
		}
	}
	kept := r.entries[:0]
	for _, t := range r.entries {
		if t.State != Running && (finished > maxFinished || now.Sub(t.FinishedAt) > keepFinished) {
			finished--
			continue
		}
		kept = append(kept, t)
	}
	r.entries = kept
}

// Start registers a running task and returns its identifier and a progress
// callback. The description is the short summary, the detail the current
// sub-step shown beneath it.
func (r *Registry) Start(description string) (int, Progress) {
	r.mu.Lock()
	r.nextID++
	id := r.nextID
	r.prune(time.Now())
	r.entries = append(r.entries, Task{
		ID:          id,
		Description: description,
		State:       Running,
		Total:       -1,
		StartedAt:   time.Now(),
	})
	onUpdate := r.onUpdate
	r.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}
	return id, func(copied, total int64) { r.Update(id, "", copied, total) }
}

// Update records progress for a task. A negative detail leaves the current
// detail unchanged.
func (r *Registry) Update(id int, detail string, copied, total int64) {
	r.mu.Lock()
	changed := false
	for index := range r.entries {
		if r.entries[index].ID != id || r.entries[index].State != Running {
			continue
		}
		if copied >= 0 {
			r.entries[index].Copied = copied
		}
		if total >= 0 {
			r.entries[index].Total = total
		}
		if detail != "" {
			r.entries[index].Detail = detail
		}
		changed = true
	}
	onUpdate := r.onUpdate
	r.mu.Unlock()
	if changed && onUpdate != nil {
		onUpdate()
	}
}

// Finish marks a task done, failed, or cancelled. err is stored for failed
// tasks; a non-nil err always fails the task.
func (r *Registry) Finish(id int, err error) {
	r.mu.Lock()
	for index := range r.entries {
		if r.entries[index].ID != id || r.entries[index].State != Running {
			continue
		}
		switch {
		case errors.Is(err, context.Canceled):
			r.entries[index].State = Cancelled
		case err != nil:
			r.entries[index].State = Failed
			r.entries[index].Err = err.Error()
		default:
			r.entries[index].State = Done
		}
		r.entries[index].FinishedAt = time.Now()
		delete(r.cancels, id)
	}
	onUpdate := r.onUpdate
	r.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}
}

// Snapshot returns a copy of all tasks, newest first.
func (r *Registry) Snapshot() []Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]Task, len(r.entries))
	copy(result, r.entries)
	// Newest first.
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}
	return result
}
