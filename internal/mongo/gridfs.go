package mongo

import (
	"context"
	"errors"
	"fmt"
	"io"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ErrGridFSFileNotFound reports a GridFS file id that matches nothing.
var ErrGridFSFileNotFound = errors.New("gridfs file not found")

func (c *Client) bucket(database, bucket string) *driver.GridFSBucket {
	return c.client.Database(database).GridFSBucket(options.GridFSBucket().SetName(bucket))
}

// GridFSFiles returns one page of a bucket's files documents, newest first,
// and the total number of files.
func (c *Client) GridFSFiles(ctx context.Context, database, bucket string, skip, limit int64) ([]bson.Raw, int64, error) {
	if err := checkNames("list gridfs files", database, bucket); err != nil {
		return nil, 0, err
	}
	files := c.client.Database(database).Collection(bucket + ".files")
	total, err := files.CountDocuments(ctx, bson.D{})
	if err != nil {
		return nil, 0, fmt.Errorf("count files of %q.%q: %w", database, bucket, err)
	}
	cursor, err := files.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "uploadDate", Value: -1}, {Key: "_id", Value: 1}}).SetSkip(skip).SetLimit(limit))
	if err != nil {
		return nil, 0, fmt.Errorf("list files of %q.%q: %w", database, bucket, err)
	}
	var documents []bson.Raw
	if err := cursor.All(ctx, &documents); err != nil {
		return nil, 0, fmt.Errorf("read files of %q.%q: %w", database, bucket, err)
	}
	return documents, total, nil
}

// GridFSTotalSize sums the length of all files in the bucket.
func (c *Client) GridFSTotalSize(ctx context.Context, database, bucket string) (int64, error) {
	if err := checkNames("size of gridfs bucket", database, bucket); err != nil {
		return 0, err
	}
	cursor, err := c.client.Database(database).Collection(bucket+".files").Aggregate(ctx, bson.A{
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: nil}, {Key: "total", Value: bson.D{{Key: "$sum", Value: "$length"}}}}}},
	})
	if err != nil {
		return 0, fmt.Errorf("sum files of %q.%q: %w", database, bucket, err)
	}
	var result []struct {
		Total bson.RawValue `bson:"total"`
	}
	if err := cursor.All(ctx, &result); err != nil {
		return 0, fmt.Errorf("read size of %q.%q: %w", database, bucket, err)
	}
	if len(result) == 0 {
		return 0, nil
	}
	switch result[0].Total.Type {
	case bson.TypeInt32:
		return int64(result[0].Total.Int32()), nil
	case bson.TypeInt64:
		return result[0].Total.Int64(), nil
	case bson.TypeDouble:
		return int64(result[0].Total.Double()), nil
	}
	return 0, nil
}

// GridFSFile returns the files document with the given _id.
func (c *Client) GridFSFile(ctx context.Context, database, bucket string, id bson.RawValue) (bson.Raw, error) {
	if err := checkNames("get gridfs file", database, bucket); err != nil {
		return nil, err
	}
	document, err := c.client.Database(database).Collection(bucket+".files").FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Raw()
	if errors.Is(err, driver.ErrNoDocuments) {
		return nil, ErrGridFSFileNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find file in %q.%q: %w", database, bucket, err)
	}
	return document, nil
}

// GridFSUpload stores the reader's content as a new file. The content type is
// kept under metadata.contentType, where current drivers and mongo-express put it.
func (c *Client) GridFSUpload(ctx context.Context, database, bucket, filename, contentType string, source io.Reader) (bson.ObjectID, error) {
	if err := checkNames("upload to gridfs", database, bucket, filename); err != nil {
		return bson.ObjectID{}, err
	}
	upload := options.GridFSUpload()
	if contentType != "" {
		upload.SetMetadata(bson.D{{Key: "contentType", Value: contentType}})
	}
	id, err := c.bucket(database, bucket).UploadFromStream(ctx, filename, source, upload)
	if err != nil {
		return bson.ObjectID{}, fmt.Errorf("upload %q to %q.%q: %w", filename, database, bucket, err)
	}
	return id, nil
}

// GridFSDownload copies the file's content to w.
func (c *Client) GridFSDownload(ctx context.Context, database, bucket string, id bson.RawValue, w io.Writer) error {
	if err := checkNames("download from gridfs", database, bucket); err != nil {
		return err
	}
	if _, err := c.bucket(database, bucket).DownloadToStream(ctx, id, w); err != nil {
		if errors.Is(err, driver.ErrFileNotFound) {
			return ErrGridFSFileNotFound
		}
		return fmt.Errorf("download from %q.%q: %w", database, bucket, err)
	}
	return nil
}

// GridFSDelete removes a file and its chunks.
func (c *Client) GridFSDelete(ctx context.Context, database, bucket string, id bson.RawValue) error {
	if err := checkNames("delete from gridfs", database, bucket); err != nil {
		return err
	}
	if err := c.bucket(database, bucket).Delete(ctx, id); err != nil {
		if errors.Is(err, driver.ErrFileNotFound) {
			return ErrGridFSFileNotFound
		}
		return fmt.Errorf("delete from %q.%q: %w", database, bucket, err)
	}
	return nil
}
