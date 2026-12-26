//go:build integration

package storage_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/storage"
)

// s3mock is not good enough here: aborting a refused multipart upload deletes
// the object that was already there, so run this against RustFS or similar.
func TestS3ServerDoesNotReplaceUnasked(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_S3_CONDITIONAL_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_S3_CONDITIONAL_URI is not set")
	}
	cfg, err := storage.ParseS3(uri)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewS3(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	bucket := "replace-test"
	_ = fs.Mkdir(t.Context(), bucket)
	t.Cleanup(func() {
		// t.Context() is already cancelled here.
		ctx := context.Background()
		_ = fs.Remove(ctx, bucket+"/run")
		_ = fs.Remove(ctx, bucket)
	})
	_ = fs.Remove(t.Context(), bucket+"/run")
	noReplace(t, fs, bucket+"/run", true)

	// More than one part (16 MiB): assembled by us, not by PutObject.
	large := strings.Repeat("0123456789abcdef", 1<<20+1)
	for name, size := range map[string]int64{"known": int64(len(large)), "unknown": -1} {
		file := bucket + "/run/large-" + name
		if err := fs.Put(t.Context(), file, strings.NewReader(large), size, false); err != nil {
			t.Fatalf("%s size: %v", name, err)
		}
		if got := content(t, fs, file); got != large {
			t.Errorf("%s size: stored %d bytes, want %d", name, len(got), len(large))
		}

		file = bucket + "/run/race-" + name
		upload := &during{r: strings.NewReader(large), step: func() {
			if err := fs.Put(t.Context(), file, strings.NewReader("early"), 5, true); err != nil {
				t.Error(err)
			}
		}}
		if err := fs.Put(t.Context(), file, upload, size, false); !errors.Is(err, storage.ErrExists) {
			t.Errorf("%s size, file that appeared meanwhile: %v", name, err)
		}
		if got := content(t, fs, file); got != "early" {
			t.Errorf("%s size, after the race = %d bytes", name, len(got))
		}
	}

	// A source that ends early must not leave a truncated file.
	for name, sent := range map[string]string{"small": "abc", "big": large} {
		file := bucket + "/run/short-" + name
		if err := fs.Put(t.Context(), file, strings.NewReader(sent), int64(len(sent))+1, false); err == nil {
			t.Errorf("short %s upload was accepted", name)
		}
		if _, _, err := fs.Open(t.Context(), file); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("short %s upload left a file: %v", name, err)
		}
	}
}
