package bsonfmt

import (
	"bytes"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ExportJSONLines renders documents as one Relaxed Extended JSON document per
// line, so the result can be imported line by line.
func ExportJSONLines(documents []bson.Raw) ([]byte, error) {
	var output bytes.Buffer
	for _, document := range documents {
		encoded, err := bson.MarshalExtJSON(document, false, false)
		if err != nil {
			return nil, fmt.Errorf("encode document as Extended JSON: %w", err)
		}
		output.Write(encoded)
		output.WriteByte('\n')
	}
	return output.Bytes(), nil
}

// ExportCSV renders documents as CSV. Columns are the ordered union of the
// first documents' top-level keys; container values are embedded as compact
// JSON text.
func ExportCSV(documents []bson.Raw) ([]byte, error) {
	columns := csvColumns(documents)

	var output bytes.Buffer
	writeCSVRow(&output, columns)
	for _, document := range documents {
		row := make([]string, len(columns))
		for index, name := range columns {
			value, err := document.LookupErr(name)
			if err != nil {
				continue
			}
			cell, err := csvCell(value)
			if err != nil {
				return nil, fmt.Errorf("render %s: %w", name, err)
			}
			row[index] = cell
		}
		writeCSVRow(&output, row)
	}
	return output.Bytes(), nil
}

// csvColumns returns the ordered union of the documents' top-level keys.
func csvColumns(documents []bson.Raw) []string {
	var columns []string
	seen := make(map[string]bool)
	for _, document := range documents {
		elements, err := document.Elements()
		if err != nil {
			continue
		}
		for _, element := range elements {
			if seen[element.Key()] {
				continue
			}
			seen[element.Key()] = true
			columns = append(columns, element.Key())
		}
	}
	return columns
}

// csvCell renders one CSV value: scalars as plain text, containers as compact
// JSON.
func csvCell(value bson.RawValue) (string, error) {
	switch value.Type {
	case bson.TypeString:
		// Strings export as their plain text; the CSV writer adds quoting.
		text, _ := value.StringValueOK()
		return text, nil
	case bson.TypeEmbeddedDocument, bson.TypeArray:
		wrapped, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: value}}, false, false)
		if err != nil {
			return "", fmt.Errorf("encode nested value: %w", err)
		}
		text := string(wrapped)
		return strings.TrimSuffix(strings.TrimPrefix(text, `{"v":`), "}"), nil
	default:
		return ScalarLabel(value)
	}
}

// writeCSVRow writes one row with RFC 4180 quoting.
func writeCSVRow(output *bytes.Buffer, row []string) {
	for index, cell := range row {
		if index > 0 {
			output.WriteByte(',')
		}
		if strings.ContainsAny(cell, ",\"\n\r") {
			output.WriteByte('"')
			output.WriteString(strings.ReplaceAll(cell, `"`, `""`))
			output.WriteByte('"')
		} else {
			output.WriteString(cell)
		}
	}
	output.WriteByte('\n')
}
