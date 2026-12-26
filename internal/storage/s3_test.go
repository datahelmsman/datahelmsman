package storage_test

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/datahelmsman/datahelmsman/internal/storage"
)

func fakeS3(t *testing.T, bucketInURI string) *storage.S3 {
	t.Helper()
	server := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(server.Close)
	uri := "s3://key:secret@" + strings.TrimPrefix(server.URL, "http://") + "/" + bucketInURI + "?secure=false"
	cfg, err := storage.ParseS3(uri)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewS3(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestS3BrowsesBucketsAndPrefixes(t *testing.T) {
	fs := fakeS3(t, "")
	ctx := t.Context()
	if err := fs.Mkdir(ctx, "photos"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Mkdir(ctx, "photos"); err == nil {
		t.Fatal("second bucket with the same name accepted")
	}
	for name, body := range map[string]string{"photos/a.txt": "alpha", "photos/2024/b.txt": "bravo", "photos/2024/c.txt": "charlie"} {
		if err := fs.Put(ctx, name, strings.NewReader(body), int64(len(body)), true); err != nil {
			t.Fatal(err)
		}
	}

	root, err := fs.List(ctx, "")
	if err != nil || len(root) != 1 || root[0].Name != "photos" || !root[0].Dir {
		t.Fatalf("root = %+v, %v", root, err)
	}
	top, err := fs.List(ctx, "photos")
	if err != nil || len(top) != 2 || top[0].Name != "2024" || !top[0].Dir || top[1].Name != "a.txt" || top[1].Size != 5 {
		t.Fatalf("photos = %+v, %v", top, err)
	}

	r, size, err := fs.Open(ctx, "photos/2024/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	_ = r.Close()
	if string(data) != "bravo" || size != 5 {
		t.Fatalf("Open = %q, %d", data, size)
	}
	if _, _, err := fs.Open(ctx, "photos/missing.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Open(missing) = %v, want ErrNotFound", err)
	}

	if err := fs.Mkdir(ctx, "photos/empty"); err != nil {
		t.Fatal(err)
	}
	if top, _ = fs.List(ctx, "photos"); len(top) != 3 {
		t.Fatalf("empty prefix not shown: %+v", top)
	}
	if inner, _ := fs.List(ctx, "photos/empty"); len(inner) != 0 {
		t.Fatalf("placeholder object listed: %+v", inner)
	}

	if err := fs.Rename(ctx, "photos/a.txt", "photos/z.txt"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Rename(ctx, "photos/z.txt", "photos/2024/b.txt"); !errors.Is(err, storage.ErrExists) {
		t.Fatalf("rename onto existing = %v", err)
	}
	if err := fs.Rename(ctx, "photos/2024", "photos/2025"); !errors.Is(err, storage.ErrUnsupported) {
		t.Fatalf("rename of a prefix = %v, want ErrUnsupported", err)
	}

	if err := fs.Remove(ctx, "photos/2024"); err != nil { // everything below the prefix
		t.Fatal(err)
	}
	if top, _ = fs.List(ctx, "photos"); len(top) != 2 { // empty + z.txt
		t.Fatalf("after removing the prefix: %+v", top)
	}
	if err := fs.Remove(ctx, "photos/z.txt"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Remove(ctx, "photos/empty"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Remove(ctx, "photos"); err != nil { // the bucket is empty now
		t.Fatal(err)
	}
}

func TestS3FixedToOneBucket(t *testing.T) {
	server := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(server.Close)
	host := strings.TrimPrefix(server.URL, "http://")
	admin, _ := storage.ParseS3("s3://k:s@" + host + "?secure=false")
	root, err := storage.NewS3(admin, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir(t.Context(), "data"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := storage.ParseS3("s3://k:s@" + host + "/data?secure=false")
	fs, err := storage.NewS3(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Put(t.Context(), "x/y.txt", bytes.NewReader([]byte("1")), 1, false); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.List(t.Context(), "")
	if err != nil || len(entries) != 1 || entries[0].Name != "x" {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if err := fs.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestParseS3(t *testing.T) {
	good, err := storage.ParseS3("s3://AK:SK@s3.example.com:9000/bucket?secure=false&region=eu&pathstyle=0")
	if err != nil || good.Endpoint != "s3.example.com:9000" || good.Bucket != "bucket" || good.Secure || good.PathStyle || good.Region != "eu" {
		t.Fatalf("ParseS3 = %+v, %v", good, err)
	}
	for _, bad := range []string{"http://AK:SK@h", "s3://h", "s3://AK@h", "s3://AK:SK@h/a/b", "s3://AK:SK@h?ca=/etc/passwd", "s3://AK:SK@/x"} {
		if _, err := storage.ParseS3(bad); err == nil {
			t.Errorf("ParseS3(%q) accepted", bad)
		}
	}
}
