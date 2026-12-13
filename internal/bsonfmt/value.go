package bsonfmt

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// FormatValue renders one BSON value for a table cell: strings as plain text,
// everything else as Relaxed Extended JSON. Values whose encoded size exceeds
// maxBytes are replaced by a marker so huge properties never reach the page.
func FormatValue(value bson.RawValue, maxBytes int) string {
	if maxBytes > 0 && len(value.Value) > maxBytes {
		return fmt.Sprintf("*** LARGE PROPERTY *** (%d bytes, limit %d)", len(value.Value), maxBytes)
	}
	if text, ok := value.StringValueOK(); ok {
		return text
	}
	encoded, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: value}}, false, false)
	if err != nil {
		return fmt.Sprintf("<%s: %v>", value.Type, err)
	}
	text := strings.TrimSuffix(strings.TrimPrefix(string(encoded), `{"v":`), "}")
	return text
}
