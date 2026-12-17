package tasks

import (
	"errors"
	"testing"
	"time"
)

func TestRegistryLifecycle(t *testing.T) {
	var updates int
	registry := NewRegistry(func() { updates++ })

	id, progress := registry.Start("copy dev → test (prefix_)")
	if id == 0 {
		t.Fatal("Start() returned id 0")
	}
	progress(10, 100)
	registry.Update(id, "copying items", 20, 100)

	snapshot := registry.Snapshot()
	if len(snapshot) != 1 {
		t.Fatalf("snapshot = %+v, want one task", snapshot)
	}
	task := snapshot[0]
	if task.Description != "copy dev → test (prefix_)" || task.State != Running ||
		task.Copied != 20 || task.Total != 100 || task.Detail != "copying items" {
		t.Fatalf("task = %+v", task)
	}

	registry.Finish(id, nil)
	if snapshot = registry.Snapshot(); snapshot[0].State != Done {
		t.Fatalf("finished task = %+v", snapshot[0])
	}
	if !snapshot[0].FinishedAt.After(time.Time{}) {
		t.Fatalf("finished task has no end time: %+v", snapshot[0])
	}

	// A failed task records its error.
	failID, _ := registry.Start("failing")
	registry.Finish(failID, errors.New("boom"))
	if snapshot = registry.Snapshot(); snapshot[0].State != Failed || snapshot[0].Err != "boom" {
		t.Fatalf("failed task = %+v", snapshot[0])
	}

	// Updates after finishing are ignored.
	registry.Update(failID, "late", 1, 1)
	if snapshot = registry.Snapshot(); snapshot[0].Copied != 0 {
		t.Fatalf("task updated after finish: %+v", snapshot[0])
	}

	// The snapshot is newest first.
	if snapshot[0].ID == id {
		t.Fatalf("snapshot order = %+v, want newest first", snapshot)
	}
	if updates == 0 {
		t.Fatal("onUpdate was never called")
	}
}

func TestFinishedTasksArePruned(t *testing.T) {
	r := NewRegistry(nil)
	for i := 0; i < 3*maxFinished; i++ {
		id, _ := r.Start("job")
		r.Finish(id, nil)
	}
	running, _ := r.Start("still going")
	if got := len(r.Snapshot()); got > maxFinished+2 {
		t.Errorf("registry keeps %d tasks", got)
	}
	found := false
	for _, task := range r.Snapshot() {
		found = found || (task.ID == running && task.State == Running)
	}
	if !found {
		t.Error("a running task was pruned")
	}
}
