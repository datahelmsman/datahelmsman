package bsonfmt

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ParseJSONLines parses one Extended JSON document per line. Empty lines are
// skipped; any invalid line fails the whole import.
func ParseJSONLines(data []byte) ([]bson.Raw, error) {
	var documents []bson.Raw
	for index, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var document bson.Raw
		if err := bson.UnmarshalExtJSON([]byte(line), false, &document); err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		if len(document) == 0 {
			return nil, fmt.Errorf("line %d: empty document", index+1)
		}
		documents = append(documents, document)
	}
	if len(documents) == 0 {
		return nil, fmt.Errorf("no documents found")
	}
	return documents, nil
}

// ParseCSV parses CSV with a header row and infers value types: integers,
// floats, and booleans become BSON numbers and booleans; everything else is a
// string. Every row yields one document keyed by the headers.
func ParseCSV(data []byte) ([]bson.Raw, error) {
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse CSV: %w", err)
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("CSV needs a header row and at least one data row")
	}

	headers := records[0]
	documents := make([]bson.Raw, 0, len(records)-1)
	for index, record := range records[1:] {
		if len(record) != len(headers) {
			return nil, fmt.Errorf("row %d has %d fields, want %d", index+2, len(record), len(headers))
		}
		document := make(bson.D, 0, len(headers))
		for column, header := range headers {
			if column >= len(record) {
				break
			}
			document = append(document, bson.E{Key: header, Value: inferCSVValue(record[column])})
		}
		if len(document) == 0 {
			return nil, fmt.Errorf("row %d has no fields", index+2)
		}
		raw, err := bson.Marshal(document)
		if err != nil {
			return nil, fmt.Errorf("encode row %d: %w", index+2, err)
		}
		documents = append(documents, raw)
	}
	return documents, nil
}

// inferCSVValue converts one CSV cell to its most likely BSON value.
func inferCSVValue(cell string) any {
	switch cell {
	case "":
		return nil
	case "true":
		return true
	case "false":
		return false
	}
	if number, err := strconv.ParseInt(cell, 10, 64); err == nil {
		return number
	}
	if value, err := strconv.ParseFloat(cell, 64); err == nil {
		return value
	}
	return cell
}

// ParseImport reads documents from a mongoexport-style file: one Extended JSON
// document per line, a JSON array of documents, or any mix of both (each
// top-level value is a document or an array of documents). Relaxed and
// canonical Extended JSON are accepted. Any invalid value fails the whole file
// so nothing is imported from a damaged file.
func ParseImport(data []byte) ([]bson.Raw, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // UTF-8 byte order mark
	decoder := json.NewDecoder(bytes.NewReader(data))
	var documents []bson.Raw
	add := func(raw json.RawMessage, where string) error {
		var document bson.Raw
		if err := bson.UnmarshalExtJSON(raw, false, &document); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		documents = append(documents, document)
		return nil
	}
	for position := 1; ; position++ {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("value %d: invalid JSON: %w", position, err)
		}
		switch raw[0] {
		case '{':
			if err := add(raw, fmt.Sprintf("document %d", len(documents)+1)); err != nil {
				return nil, err
			}
		case '[':
			var items []json.RawMessage
			if err := json.Unmarshal(raw, &items); err != nil {
				return nil, fmt.Errorf("value %d: invalid JSON array: %w", position, err)
			}
			for _, item := range items {
				if len(item) == 0 || item[0] != '{' {
					return nil, fmt.Errorf("document %d: array items must be documents", len(documents)+1)
				}
				if err := add(item, fmt.Sprintf("document %d", len(documents)+1)); err != nil {
					return nil, err
				}
			}
		default:
			return nil, fmt.Errorf("value %d: expected a document or an array of documents", position)
		}
	}
	if len(documents) == 0 {
		return nil, fmt.Errorf("no documents found")
	}
	return documents, nil
}
