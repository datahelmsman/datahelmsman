package service

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/bsonfmt"
)

// importBatchDocuments and importBatchBytes bound one insert so a large file
// neither exceeds the server's message size nor holds everything in one write.
const (
	importBatchDocuments = 1000
	importBatchBytes     = 16 << 20
)

// Export calls fn for every document the request selects: all matches, not
// one page, in the request's sort order and projection. The document is only
// valid during the call; copy it to keep it. Errors raised by fn are returned
// unchanged.
func (p *Pool) Export(ctx context.Context, name, database, collection string, request DocumentsRequest, fn func(bson.Raw) error) error {
	filter, pipeline, err := filterOrPipeline(request)
	if err != nil {
		return err
	}
	projection, err := parseProjection(request.Projection)
	if err != nil {
		return err
	}
	client, err := p.documentClient(ctx, name, database, collection)
	if err != nil {
		return err
	}
	sortOrder, err := resolveSort(request)
	if err != nil {
		return err
	}
	return client.Stream(ctx, database, collection, filter, projection, sortOrder, pipeline, fn)
}

// Import inserts the documents of a mongoexport-style file (see
// bsonfmt.ParseImport) and returns how many were inserted. The whole file is
// validated before anything is written. Inserts are ordered, so a failure
// part-way (for example a duplicate _id) leaves the earlier documents in
// place; the error says how many were inserted.
func (p *Pool) Import(ctx context.Context, name, database, collection string, data []byte) (int, error) {
	documents, err := bsonfmt.ParseImport(data)
	if err != nil {
		return 0, badDocument("%v", err)
	}
	client, err := p.writableDocumentClient(ctx, name, database, collection)
	if err != nil {
		return 0, err
	}
	inserted := 0
	for start := 0; start < len(documents); {
		end, size := start, 0
		for end < len(documents) && end-start < importBatchDocuments && (end == start || size+len(documents[end]) <= importBatchBytes) {
			size += len(documents[end])
			end++
		}
		if err := client.InsertMany(ctx, database, collection, documents[start:end]); err != nil {
			return inserted, badDocument("import stopped: %d of %d documents were inserted in earlier batches (the failing batch may be partly inserted): %v", inserted, len(documents), err)
		}
		inserted = end
		start = end
	}
	return inserted, nil
}
