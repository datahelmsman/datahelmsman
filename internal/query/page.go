package query

import "go.mongodb.org/mongo-driver/v2/bson"

// Page locates one page of a query result. The zero Page is the first page.
type Page struct {
	// After is an exclusive lower bound on _id used for range paging. It is
	// meaningful only when the sort is a plain ascending _id sort and the
	// projection includes _id.
	After *bson.ObjectID
	// Skip is the number of matching documents to skip when range paging is
	// unavailable.
	Skip int64
}
