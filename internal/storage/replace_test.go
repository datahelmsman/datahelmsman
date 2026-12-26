package storage_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/storage"
)

// during runs a step when the upload starts to read, after any early check.
type during struct {
	step func()
	r    io.Reader
}

func (d *during) Read(p []byte) (int, error) {
	if d.step != nil {
		d.step()
		d.step = nil
	}
	return d.r.Read(p)
}

func content(t *testing.T, fs storage.FS, file string) string {
	t.Helper()
	r, _, err := fs.Open(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// noReplace checks that a file is only overwritten on request.
func noReplace(t *testing.T, fs storage.FS, dir string, race bool) {
	t.Helper()
	ctx := context.Background()
	put := func(name, body string, replace bool) error {
		return fs.Put(ctx, storage.Join(dir, name), strings.NewReader(body), int64(len(body)), replace)
	}
	if err := put("keep", "first", false); err != nil {
		t.Fatal(err)
	}
	if err := put("keep", "second", false); !errors.Is(err, storage.ErrExists) {
		t.Errorf("second write: %v", err)
	}
	if got := content(t, fs, storage.Join(dir, "keep")); got != "first" {
		t.Errorf("kept = %q", got)
	}
	if err := put("keep", "third", true); err != nil {
		t.Fatal(err)
	}
	if got := content(t, fs, storage.Join(dir, "keep")); got != "third" {
		t.Errorf("replaced = %q", got)
	}
	if !race {
		return
	}
	upload := &during{r: strings.NewReader("late"), step: func() {
		if err := put("race", "early", true); err != nil {
			t.Error(err)
		}
	}}
	// Size unknown, as when an export is saved: S3 takes the multipart way.
	if err := fs.Put(ctx, storage.Join(dir, "race"), upload, -1, false); !errors.Is(err, storage.ErrExists) {
		t.Errorf("file that appeared meanwhile: %v", err)
	}
	if got := content(t, fs, storage.Join(dir, "race")); got != "early" {
		t.Errorf("after the race = %q", got)
	}
	entries, err := fs.List(ctx, dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("leftovers: %v %v", entries, err)
	}
}

func TestLocalDoesNotReplaceUnasked(t *testing.T) {
	fs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	noReplace(t, fs, "", true)
}

func TestSFTPDoesNotReplaceUnasked(t *testing.T) {
	noReplace(t, openSFTP(t, t.TempDir()), "", true)
}

// The fake S3 server ignores conditional writes; the integration test runs
// the race against real servers.
func TestS3DoesNotReplaceUnasked(t *testing.T) {
	fs := fakeS3(t, "")
	if err := fs.Mkdir(t.Context(), "data"); err != nil {
		t.Fatal(err)
	}
	noReplace(t, fs, "data", false)
}
