package bsonfmt

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CSVFlat renders documents like mongo-express' CSV export: nested documents
// are flattened into dotted columns ("a.b"), arrays stay JSON text, ObjectIds
// read ObjectId("..."), and the columns are the union of all keys in first-seen
// order. Header cells and string cells are always quoted, and text that could be read as a spreadsheet formula is prefixed with an apostrophe; numbers and booleans
// are not; missing values and null are empty. Rows are joined with "\n" and
// there is no trailing newline. No documents give an empty string.
func CSVFlat(documents []bson.Raw) (string, error) {
	type row map[string]string
	var columns []string
	seen := map[string]bool{}
	rows := make([]row, 0, len(documents))
	for _, document := range documents {
		cells := row{}
		if err := flattenInto(cells, "", document, func(key string) {
			if !seen[key] {
				seen[key] = true
				columns = append(columns, key)
			}
		}); err != nil {
			return "", err
		}
		rows = append(rows, cells)
	}
	if len(documents) == 0 {
		return "", nil
	}

	var out strings.Builder
	for index, column := range columns {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteString(quoteCSV(column))
	}
	for _, cells := range rows {
		out.WriteByte('\n')
		for index, column := range columns {
			if index > 0 {
				out.WriteByte(',')
			}
			out.WriteString(cells[column])
		}
	}
	return out.String(), nil
}

// quoteCSV quotes a text cell. Text a spreadsheet would read as a formula (it
// starts with = + - @, tab or CR) gets a leading apostrophe, which Excel and
// LibreOffice show as plain text. Numbers never pass through here.
func quoteCSV(text string) string {
	if text != "" && strings.ContainsRune("=+-@\t\r", rune(text[0])) {
		text = "'" + text
	}
	return `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
}

// maxFlattenDepth bounds nesting; MongoDB itself allows 100 levels.
const maxFlattenDepth = 100

func flattenInto(cells map[string]string, prefix string, document bson.Raw, register func(string)) error {
	return flattenDepth(cells, prefix, document, register, 0)
}

func flattenDepth(cells map[string]string, prefix string, document bson.Raw, register func(string), depth int) error {
	if depth > maxFlattenDepth {
		return fmt.Errorf("document is nested deeper than %d levels", maxFlattenDepth)
	}
	elements, err := document.Elements()
	if err != nil {
		return fmt.Errorf("read document: %w", err)
	}
	for _, element := range elements {
		key := prefix + element.Key()
		value, err := element.ValueErr()
		if err != nil {
			return fmt.Errorf("read field %q: %w", key, err)
		}
		if value.Type == bson.TypeEmbeddedDocument {
			if nested := value.Document(); len(nested) > 5 { // 5 bytes is the empty document
				if err := flattenDepth(cells, key+".", nested, register, depth+1); err != nil {
					return err
				}
				continue
			}
		}
		cell, err := csvValue(value)
		if err != nil {
			return fmt.Errorf("field %q: %w", key, err)
		}
		register(key)
		cells[key] = cell
	}
	return nil
}

// csvValue renders a leaf value: numbers and booleans bare, null empty,
// everything else as a quoted string.
func csvValue(value bson.RawValue) (string, error) {
	switch value.Type {
	case bson.TypeNull, bson.TypeUndefined:
		return "", nil
	case bson.TypeBoolean:
		return strconv.FormatBool(value.Boolean()), nil
	case bson.TypeInt32:
		return strconv.FormatInt(int64(value.Int32()), 10), nil
	case bson.TypeInt64:
		return strconv.FormatInt(value.Int64(), 10), nil
	case bson.TypeDouble:
		return strconv.FormatFloat(value.Double(), 'g', -1, 64), nil
	case bson.TypeString:
		return quoteCSV(value.StringValue()), nil
	case bson.TypeObjectID:
		return quoteCSV(`ObjectId("` + value.ObjectID().Hex() + `")`), nil
	case bson.TypeDateTime:
		return quoteCSV(time.UnixMilli(value.DateTime()).UTC().Format("2006-01-02T15:04:05.000Z")), nil
	case bson.TypeDecimal128:
		return quoteCSV(value.Decimal128().String()), nil
	}
	encoded, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: value}}, false, false)
	if err != nil {
		return "", fmt.Errorf("encode %s value: %w", value.Type, err)
	}
	return quoteCSV(strings.TrimSuffix(strings.TrimPrefix(string(encoded), `{"v":`), "}")), nil
}
