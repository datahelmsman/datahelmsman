package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// windowState is what the next start restores.
type windowState struct {
	Width, Height int
	X, Y          int
	Placed        bool
}

func statePath(dir string) string { return filepath.Join(dir, "window.json") }

func loadWindowState(dir string) windowState {
	state := windowState{Width: 1500, Height: 950}
	data, err := os.ReadFile(statePath(dir))
	if err != nil {
		return state
	}
	var saved windowState
	if json.Unmarshal(data, &saved) != nil || saved.Width < 600 || saved.Height < 400 || saved.Width > 10000 || saved.Height > 10000 {
		return state
	}
	return saved
}

func saveWindowState(dir string, state windowState) {
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	_ = os.WriteFile(statePath(dir), data, 0o600)
}
