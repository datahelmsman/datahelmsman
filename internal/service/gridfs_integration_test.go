//go:build integration

package service_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/datahelmsman/datahelmsman/internal/service"
)

func TestGridFSAgainstRealMongo(t *testing.T) {
	pool, _ := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := pool.CreateBucket(ctx, "t", testDB, "fs"); err != nil {
		t.Fatal(err)
	}
	if err := pool.CreateBucket(ctx, "t", testDB, "fs"); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("second create = %v, want ErrAlreadyExists", err)
	}
	if err := pool.CreateBucket(ctx, "t", testDB, "x.files"); !errors.Is(err, service.ErrBadName) {
		t.Errorf("suffix create = %v, want ErrBadName", err)
	}
	buckets, err := pool.GridFSBuckets(ctx, "t", testDB)
	if err != nil || len(buckets) != 1 || buckets[0] != "fs" {
		t.Fatalf("buckets = %v, %v", buckets, err)
	}

	// 600 KB spans several 255 KiB chunks.
	content := bytes.Repeat([]byte("0123456789"), 60000)
	if err := pool.GridFSUpload(ctx, "t", testDB, "fs", "big.txt", "text/plain", bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	if err := pool.GridFSUpload(ctx, "t", testDB, "fs", "", "text/plain", strings.NewReader("x")); !errors.Is(err, service.ErrBadDocument) {
		t.Errorf("nameless upload = %v", err)
	}
	if err := pool.GridFSUpload(ctx, "t", testDB, "nope", "a", "", strings.NewReader("x")); !errors.Is(err, service.ErrBucketNotFound) {
		t.Errorf("unknown bucket = %v", err)
	}

	// A file of the older layout: contentType at the top level.
	legacy := bson.D{{Key: "filename", Value: "old.txt"}, {Key: "length", Value: int64(3)}, {Key: "chunkSize", Value: int32(261120)},
		{Key: "uploadDate", Value: bson.NewDateTimeFromTime(time.Now())}, {Key: "contentType", Value: "text/plain"}}
	legacyID, err := rawDB(t).Collection("fs.files").InsertOne(ctx, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB(t).Collection("fs.chunks").InsertOne(ctx, bson.D{{Key: "files_id", Value: legacyID.InsertedID}, {Key: "n", Value: int32(0)}, {Key: "data", Value: bson.Binary{Data: []byte("old")}}}); err != nil {
		t.Fatal(err)
	}

	listing, err := pool.GridFSFiles(ctx, "t", testDB, "fs", 0)
	if err != nil {
		t.Fatal(err)
	}
	if listing.Count != 2 || len(listing.Files) != 2 {
		t.Fatalf("listing = %+v", listing)
	}
	if want := int64(len(content)) + 3; listing.TotalSize != want {
		t.Errorf("TotalSize = %d, want %d", listing.TotalSize, want)
	}
	byName := map[string]service.GridFSFile{}
	for _, file := range listing.Files {
		byName[file.Name] = file
	}
	big, old := byName["big.txt"], byName["old.txt"]
	if big.ContentType != "text/plain" || big.Length != int64(len(content)) || big.Metadata != "" {
		t.Errorf("big = %+v", big)
	}
	if old.ContentType != "text/plain" {
		t.Errorf("legacy contentType = %q", old.ContentType)
	}

	for _, test := range []struct {
		file service.GridFSFile
		want []byte
	}{{big, content}, {old, []byte("old")}} {
		var out bytes.Buffer
		var seen service.GridFSFile
		err := pool.GridFSDownload(ctx, "t", testDB, "fs", test.file.ID, func(f service.GridFSFile) { seen = f }, &out)
		if err != nil || !bytes.Equal(out.Bytes(), test.want) || seen.ContentType != "text/plain" {
			t.Errorf("download %s: err=%v equal=%v type=%q", test.file.Name, err, bytes.Equal(out.Bytes(), test.want), seen.ContentType)
		}
	}
	err = pool.GridFSDownload(ctx, "t", testDB, "fs", `{"$oid":"64b000000000000000000001"}`, func(service.GridFSFile) { t.Error("start called") }, &bytes.Buffer{})
	if !errors.Is(err, service.ErrFileNotFound) {
		t.Errorf("missing file = %v", err)
	}

	if err := pool.GridFSDelete(ctx, "t", testDB, "fs", big.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := rawDB(t).Collection("fs.chunks").CountDocuments(ctx, bson.D{}); n != 1 {
		t.Errorf("chunks left = %d, want 1 (the legacy file's)", n)
	}
	if err := pool.GridFSDelete(ctx, "t", testDB, "fs", big.ID); !errors.Is(err, service.ErrFileNotFound) {
		t.Errorf("second delete = %v", err)
	}

	if err := pool.DropBucket(ctx, "t", testDB, "fs"); err != nil {
		t.Fatal(err)
	}
	if buckets, _ := pool.GridFSBuckets(ctx, "t", testDB); len(buckets) != 0 {
		t.Errorf("buckets after drop = %v", buckets)
	}
}

func rawDB(t *testing.T) *driver.Database {
	t.Helper()
	raw, err := driver.Connect(options.Client().ApplyURI(os.Getenv("DATAHELMSMAN_TEST_URI")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Disconnect(context.Background()) })
	return raw.Database(testDB)
}
