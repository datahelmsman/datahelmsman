package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/mongo"
)

// ErrBucketNotFound reports a GridFS bucket that does not exist.
var ErrBucketNotFound = errors.New("gridfs bucket not found")

// ErrFileNotFound reports a GridFS file that does not exist.
var ErrFileNotFound = errors.New("gridfs file not found")

// GridFSFile describes one stored file.
type GridFSFile struct {
	// ID is the file's _id as Canonical Extended JSON, usable in URLs.
	ID          string
	Name        string
	Length      int64
	ChunkSize   int64
	ContentType string
	UploadDate  time.Time
	// Metadata is the remaining metadata (contentType lifted out) as JSON,
	// empty when there is none.
	Metadata string
}

// GridFSListing is one page of a bucket's files.
type GridFSListing struct {
	Files []GridFSFile
	Count int64
	Skip  int64
	Limit int64
	// AvgChunkSize is the mean chunk size of the files on this page.
	AvgChunkSize int64
	// TotalSize is the summed length of every file in the bucket.
	TotalSize int64
}

// BucketsFrom returns the GridFS buckets among collection names: every name
// with a ".files" suffix that also has a matching ".chunks" collection.
func BucketsFrom(collections []string) []string {
	buckets := []string{}
	for _, name := range collections {
		prefix, ok := strings.CutSuffix(name, ".files")
		if ok && prefix != "" && slices.Contains(collections, prefix+".chunks") {
			buckets = append(buckets, prefix)
		}
	}
	slices.Sort(buckets)
	return buckets
}

// GridFSBuckets lists the buckets of a database.
func (p *Pool) GridFSBuckets(ctx context.Context, name, database string) ([]string, error) {
	collections, err := p.Collections(ctx, name, database)
	if err != nil {
		return nil, err
	}
	return BucketsFrom(collections), nil
}

func (p *Pool) bucketClient(ctx context.Context, name, database, bucket string, write bool) (*mongo.Client, error) {
	var client *mongo.Client
	var err error
	if write {
		client, err = p.writeClient(ctx, name)
	} else {
		client, err = p.client(ctx, name)
	}
	if err != nil {
		return nil, err
	}
	collections, err := collectionsOf(ctx, client, database)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(BucketsFrom(collections), bucket) {
		return nil, fmt.Errorf("%w: %q", ErrBucketNotFound, bucket)
	}
	return client, nil
}

// GridFSFiles lists one page of a bucket's files, newest first.
func (p *Pool) GridFSFiles(ctx context.Context, name, database, bucket string, skip int64) (GridFSListing, error) {
	client, err := p.bucketClient(ctx, name, database, bucket, false)
	if err != nil {
		return GridFSListing{}, err
	}
	skip = max(skip, 0)
	documents, total, err := client.GridFSFiles(ctx, database, bucket, skip, p.pageSize)
	if err != nil {
		return GridFSListing{}, err
	}
	listing := GridFSListing{Count: total, Skip: skip, Limit: p.pageSize}
	if listing.TotalSize, err = client.GridFSTotalSize(ctx, database, bucket); err != nil {
		return GridFSListing{}, err
	}
	var chunkSum int64
	for _, document := range documents {
		file := fileInfo(document)
		chunkSum += file.ChunkSize
		listing.Files = append(listing.Files, file)
	}
	if len(documents) > 0 {
		listing.AvgChunkSize = chunkSum / int64(len(documents))
	}
	return listing, nil
}

// fileInfo reads a files document. Drivers before v7 stored contentType at the
// top level, current ones under metadata; both are understood and shown alike.
func fileInfo(document bson.Raw) GridFSFile {
	file := GridFSFile{}
	file.ID, _ = DocumentID(document)
	file.Name, _ = document.Lookup("filename").StringValueOK()
	file.Length = number(document.Lookup("length"))
	file.ChunkSize = number(document.Lookup("chunkSize"))
	if date, ok := document.Lookup("uploadDate").TimeOK(); ok {
		file.UploadDate = date
	}
	file.ContentType, _ = document.Lookup("contentType").StringValueOK()
	if metadata, ok := document.Lookup("metadata").DocumentOK(); ok {
		rest := bson.D{}
		elements, _ := metadata.Elements()
		for _, element := range elements {
			if element.Key() == "contentType" {
				if text, ok := element.Value().StringValueOK(); ok {
					file.ContentType = text
					continue
				}
			}
			value, _ := element.ValueErr()
			rest = append(rest, bson.E{Key: element.Key(), Value: value})
		}
		if len(rest) > 0 {
			if text, err := bson.MarshalExtJSON(rest, false, false); err == nil {
				file.Metadata = string(text)
			}
		}
	}
	return file
}

func number(value bson.RawValue) int64 {
	switch value.Type {
	case bson.TypeInt32:
		return int64(value.Int32())
	case bson.TypeInt64:
		return value.Int64()
	case bson.TypeDouble:
		return int64(value.Double())
	}
	return 0
}

// GridFSUpload stores a file in an existing bucket.
func (p *Pool) GridFSUpload(ctx context.Context, name, database, bucket, filename, contentType string, source io.Reader) error {
	if strings.TrimSpace(filename) == "" {
		return badDocument("the file has no name")
	}
	client, err := p.bucketClient(ctx, name, database, bucket, true)
	if err != nil {
		return err
	}
	_, err = client.GridFSUpload(ctx, database, bucket, filename, contentType, source)
	return err
}

// GridFSDownload looks the file up, calls start with its description (so the
// caller can write headers), then streams the content to w.
func (p *Pool) GridFSDownload(ctx context.Context, name, database, bucket, idText string, start func(GridFSFile), w io.Writer) error {
	client, err := p.bucketClient(ctx, name, database, bucket, false)
	if err != nil {
		return err
	}
	id, err := ParseDocumentID(idText)
	if err != nil {
		return err
	}
	document, err := client.GridFSFile(ctx, database, bucket, id)
	if errors.Is(err, mongo.ErrGridFSFileNotFound) {
		return fmt.Errorf("%w: %s", ErrFileNotFound, idText)
	}
	if err != nil {
		return err
	}
	start(fileInfo(document))
	return client.GridFSDownload(ctx, database, bucket, document.Lookup("_id"), w)
}

// GridFSDelete removes a file with its chunks.
func (p *Pool) GridFSDelete(ctx context.Context, name, database, bucket, idText string) error {
	if err := p.mayDelete(name); err != nil {
		return err
	}
	client, err := p.bucketClient(ctx, name, database, bucket, true)
	if err != nil {
		return err
	}
	id, err := ParseDocumentID(idText)
	if err != nil {
		return err
	}
	document, err := client.GridFSFile(ctx, database, bucket, id)
	if errors.Is(err, mongo.ErrGridFSFileNotFound) {
		return fmt.Errorf("%w: %s", ErrFileNotFound, idText)
	}
	if err != nil {
		return err
	}
	return client.GridFSDelete(ctx, database, bucket, document.Lookup("_id"))
}

// CreateBucket creates the two collections of an empty bucket.
func (p *Pool) CreateBucket(ctx context.Context, name, database, bucket string) error {
	if err := ValidateCollectionName(bucket); err != nil {
		return err
	}
	if strings.HasSuffix(bucket, ".files") || strings.HasSuffix(bucket, ".chunks") {
		return fmt.Errorf("%w: give the bucket name without .files or .chunks", ErrBadName)
	}
	client, err := p.writeClient(ctx, name)
	if err != nil {
		return err
	}
	existing, err := collectionsOf(ctx, client, database)
	if err != nil {
		return err
	}
	for _, suffix := range []string{".files", ".chunks"} {
		if slices.Contains(existing, bucket+suffix) {
			return fmt.Errorf("%w: collection %q", ErrAlreadyExists, bucket+suffix)
		}
	}
	for _, suffix := range []string{".files", ".chunks"} {
		if err := client.CreateCollection(ctx, database, bucket+suffix); err != nil {
			return err
		}
	}
	return nil
}

// DropBucket deletes a bucket's files and chunks collections.
func (p *Pool) DropBucket(ctx context.Context, name, database, bucket string) error {
	if err := p.mayDelete(name); err != nil {
		return err
	}
	client, err := p.bucketClient(ctx, name, database, bucket, true)
	if err != nil {
		return err
	}
	for _, suffix := range []string{".files", ".chunks"} {
		if err := client.DropCollection(ctx, database, bucket+suffix); err != nil {
			return err
		}
	}
	return nil
}
