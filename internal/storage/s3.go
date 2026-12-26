package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/datahelmsman/datahelmsman/internal/safeurl"
)

// S3Config is parsed from the connection URI
// s3://ACCESS:SECRET@host[:port][/bucket]?secure=false&region=eu-west-1&pathstyle=1
type S3Config struct {
	Endpoint, Access, Secret, Region string
	// Bucket restricts the browser to one bucket; empty lists all buckets.
	Bucket string
	// Secure is https (the default); PathStyle forces path-style addressing,
	// which most self-hosted servers need.
	Secure, PathStyle bool
}

// ParseS3 reads the connection URI.
func ParseS3(raw string) (S3Config, error) {
	u, err := safeurl.Parse(raw)
	if err != nil {
		return S3Config{}, fmt.Errorf("s3 uri: %w", err)
	}
	if u.Scheme != "s3" {
		return S3Config{}, errors.New("s3 uri must start with s3://")
	}
	if u.Hostname() == "" {
		return S3Config{}, errors.New("s3 uri needs the endpoint host")
	}
	cfg := S3Config{Endpoint: u.Host, Secure: true, PathStyle: true}
	cfg.Access = u.User.Username()
	cfg.Secret, _ = u.User.Password()
	if cfg.Access == "" || cfg.Secret == "" {
		return S3Config{}, errors.New("s3 uri needs access key and secret key (s3://ACCESS:SECRET@host)")
	}
	cfg.Bucket = strings.Trim(u.Path, "/")
	if strings.Contains(cfg.Bucket, "/") {
		return S3Config{}, errors.New("s3 uri: the path may only name a bucket")
	}
	for key, values := range u.Query() {
		value := values[len(values)-1]
		switch key {
		case "secure":
			cfg.Secure = value != "false" && value != "0"
		case "pathstyle":
			cfg.PathStyle = value != "false" && value != "0"
		case "region":
			cfg.Region = value
		default:
			return S3Config{}, fmt.Errorf("s3 uri: option %q is not allowed", key)
		}
	}
	return cfg, nil
}

// S3 browses an S3-compatible object store: AWS, MinIO, Ceph, Cloudflare R2,
// Backblaze, Wasabi and so on. The first path part is the bucket unless the
// connection is fixed to one; "directories" are key prefixes.
type S3 struct {
	client *minio.Client
	bucket string
}

// NewS3 connects. dial, when not nil, opens the network connections (SSH
// tunnel).
func NewS3(cfg S3Config, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*S3, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if dial != nil {
		transport.DialContext = dial
		transport.Proxy = nil
	}
	lookup := minio.BucketLookupPath
	if !cfg.PathStyle {
		lookup = minio.BucketLookupDNS
	}
	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds: credentials.NewStaticV4(cfg.Access, cfg.Secret, ""), Secure: cfg.Secure, Region: cfg.Region,
		Transport: transport, BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	return &S3{client: client, bucket: cfg.Bucket}, nil
}

// split separates the bucket from the key.
func (s *S3) split(p string) (bucket, key string) {
	if s.bucket != "" {
		return s.bucket, p
	}
	bucket, key, _ = strings.Cut(p, "/")
	return bucket, key
}

func s3Err(err error) error {
	if err == nil {
		return nil
	}
	switch minio.ToErrorResponse(err).Code {
	case "NoSuchKey", "NoSuchBucket", "NotFound":
		return ErrNotFound
	case "BucketAlreadyOwnedByYou", "BucketAlreadyExists":
		return ErrExists
	}
	return err
}

// Ping checks that the credentials work.
func (s *S3) Ping(ctx context.Context) error {
	if s.bucket != "" {
		ok, err := s.client.BucketExists(ctx, s.bucket)
		if err != nil {
			return s3Err(err)
		}
		if !ok {
			return ErrNotFound
		}
		return nil
	}
	_, err := s.client.ListBuckets(ctx)
	return s3Err(err)
}

// List implements FS.
func (s *S3) List(ctx context.Context, dir string) ([]Entry, error) {
	if dir == "" && s.bucket == "" {
		buckets, err := s.client.ListBuckets(ctx)
		if err != nil {
			return nil, s3Err(err)
		}
		entries := make([]Entry, 0, len(buckets))
		for _, b := range buckets {
			entries = append(entries, Entry{Name: b.Name, Dir: true, Modified: b.CreationDate})
		}
		Sort(entries)
		return entries, nil
	}
	bucket, key := s.split(dir)
	prefix := ""
	if key != "" {
		prefix = key + "/"
	}
	var entries []Entry
	folders := map[string]bool{}
	for object := range s.client.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: prefix}) {
		if object.Err != nil {
			return nil, s3Err(object.Err)
		}
		name := strings.TrimPrefix(object.Key, prefix)
		if name == "" { // the placeholder object of the directory itself
			continue
		}
		if folder, ok := strings.CutSuffix(name, "/"); ok {
			// A folder with a placeholder object may be listed twice.
			if !folders[folder] {
				folders[folder] = true
				entries = append(entries, Entry{Name: folder, Dir: true})
			}
			continue
		}
		entries = append(entries, Entry{Name: name, Size: object.Size, Modified: object.LastModified})
	}
	Sort(entries)
	return entries, nil
}

// Open implements FS.
func (s *S3) Open(ctx context.Context, file string) (io.ReadCloser, int64, error) {
	bucket, key := s.split(file)
	if key == "" {
		return nil, 0, ErrBadPath
	}
	object, err := s.client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, s3Err(err)
	}
	info, err := object.Stat()
	if err != nil {
		_ = object.Close()
		return nil, 0, s3Err(err)
	}
	return object, info.Size, nil
}

// s3PartSize is the size of one upload part; with minio's limit of 10000 parts
// it allows objects of about 156 GiB.
const s3PartSize = 16 << 20

// Put implements FS.
func (s *S3) Put(ctx context.Context, file string, r io.Reader, size int64, replace bool) error {
	bucket, key := s.split(file)
	if key == "" {
		return ErrBadPath
	}
	if replace {
		_, err := s.client.PutObject(ctx, bucket, key, r, size, minio.PutObjectOptions{PartSize: s3PartSize})
		return s3Err(err)
	}
	switch _, err := s.client.StatObject(ctx, bucket, key, minio.StatObjectOptions{}); {
	case err == nil:
		return ErrExists
	case minio.ToErrorResponse(err).Code != "NoSuchKey":
		return s3Err(err)
	}
	err := s.putNew(ctx, bucket, key, r, size)
	if err != nil && minio.ToErrorResponse(err).Code == "PreconditionFailed" {
		return ErrExists
	}
	return s3Err(err)
}

// putNew uploads with "If-None-Match: *", so that the server refuses the write
// if the object appeared meanwhile. minio's PutObject drops that condition when
// it completes a multipart upload, so large uploads are assembled here.
func (s *S3) putNew(ctx context.Context, bucket, key string, r io.Reader, size int64) (err error) {
	condition := minio.PutObjectOptions{PartSize: s3PartSize}
	condition.SetMatchETagExcept("*")

	var part bytes.Buffer
	var total int64
	// next reads one part and reports whether it was the last one.
	next := func() (bool, error) {
		part.Reset()
		n, err := io.CopyN(&part, r, s3PartSize)
		total += n
		if !errors.Is(err, io.EOF) {
			return false, err
		}
		if size >= 0 && total != size {
			return true, io.ErrUnexpectedEOF // never store a truncated file
		}
		return true, nil
	}

	last, err := next()
	if err != nil {
		return err
	}
	if last {
		_, err = s.client.PutObject(ctx, bucket, key, bytes.NewReader(part.Bytes()), total, condition)
		return err
	}

	core := minio.Core{Client: s.client}
	id, err := core.NewMultipartUpload(ctx, bucket, key, minio.PutObjectOptions{})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// Also after a cancelled request: the parts would stay billed.
			abort, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = core.AbortMultipartUpload(abort, bucket, key, id)
		}
	}()
	var parts []minio.CompletePart
	for number := 1; ; number++ {
		if part.Len() > 0 {
			uploaded, err := core.PutObjectPart(ctx, bucket, key, id, number,
				bytes.NewReader(part.Bytes()), int64(part.Len()), minio.PutObjectPartOptions{})
			if err != nil {
				return err
			}
			parts = append(parts, minio.CompletePart{PartNumber: number, ETag: uploaded.ETag})
		}
		if last {
			break
		}
		if last, err = next(); err != nil {
			return err
		}
	}
	_, err = core.CompleteMultipartUpload(ctx, bucket, key, id, parts, condition)
	return err
}

// Mkdir implements FS: a bucket at the root, otherwise a zero-byte
// placeholder object so that the empty prefix shows up.
func (s *S3) Mkdir(ctx context.Context, dir string) error {
	if s.bucket == "" && !strings.Contains(dir, "/") {
		return s3Err(s.client.MakeBucket(ctx, dir, minio.MakeBucketOptions{}))
	}
	bucket, key := s.split(dir)
	if key == "" {
		return ErrBadPath
	}
	_, err := s.client.PutObject(ctx, bucket, key+"/", strings.NewReader(""), 0, minio.PutObjectOptions{})
	return s3Err(err)
}

// Remove implements FS: an object, or everything below a prefix; an empty
// bucket at the root.
func (s *S3) Remove(ctx context.Context, p string) error {
	if p == "" {
		return ErrBadPath
	}
	if s.bucket == "" && !strings.Contains(p, "/") {
		return s3Err(s.client.RemoveBucket(ctx, p))
	}
	bucket, key := s.split(p)
	if key == "" {
		return ErrBadPath
	}
	if _, err := s.client.StatObject(ctx, bucket, key, minio.StatObjectOptions{}); err == nil {
		return s3Err(s.client.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}))
	}
	keys := make(chan minio.ObjectInfo)
	go func() {
		defer close(keys)
		for object := range s.client.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: key + "/", Recursive: true}) {
			if object.Err != nil {
				return
			}
			keys <- object
		}
	}()
	var failed error
	for result := range s.client.RemoveObjects(ctx, bucket, keys, minio.RemoveObjectsOptions{}) {
		failed = errors.Join(failed, result.Err)
	}
	return s3Err(failed)
}

// RemoveFile implements FS.
func (s *S3) RemoveFile(ctx context.Context, file string) error {
	bucket, key := s.split(file)
	if bucket == "" || key == "" {
		return ErrBadPath
	}
	if _, err := s.client.StatObject(ctx, bucket, key, minio.StatObjectOptions{}); err != nil {
		return s3Err(err)
	}
	return s3Err(s.client.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}))
}

// Rename implements FS for single objects (copy, then delete); S3 has no
// cheap directory rename.
func (s *S3) Rename(ctx context.Context, from, to string) error {
	fromBucket, fromKey := s.split(from)
	toBucket, toKey := s.split(to)
	if fromKey == "" || toKey == "" {
		return ErrUnsupported
	}
	if _, err := s.client.StatObject(ctx, fromBucket, fromKey, minio.StatObjectOptions{}); err != nil {
		if minio.ToErrorResponse(err).Code == "NotFound" || minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return ErrUnsupported // a prefix, not an object
		}
		return s3Err(err)
	}
	if _, err := s.client.StatObject(ctx, toBucket, toKey, minio.StatObjectOptions{}); err == nil {
		return ErrExists
	}
	_, err := s.client.CopyObject(ctx,
		minio.CopyDestOptions{Bucket: toBucket, Object: toKey},
		minio.CopySrcOptions{Bucket: fromBucket, Object: fromKey})
	if err != nil {
		return s3Err(err)
	}
	return s3Err(s.client.RemoveObject(ctx, fromBucket, fromKey, minio.RemoveObjectOptions{}))
}

// Close implements FS.
func (s *S3) Close() error { return nil }
