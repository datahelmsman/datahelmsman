package sqldb

import (
	"context"
	"strings"
)

// Search limits keep one request from walking a huge catalogue.
const (
	MaxSearchHits   = 200
	maxSearchTables = 2000
)

// Hit is one table or column whose name matches a search.
type Hit struct {
	Schema, Table string
	// Column is empty when the table name itself matched.
	Column string
	View   bool
}

// SearchResult lists the hits; Truncated is set when a limit cut the search.
type SearchResult struct {
	Hits      []Hit
	Truncated bool
}

// Search finds tables, views and columns whose names contain the query,
// ignoring case. It reads the catalogue only, never table data.
func (d *DB) Search(ctx context.Context, query string) (SearchResult, error) {
	var result SearchResult
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return result, nil
	}
	schemas, err := d.dialect.Schemas(ctx, d.sql)
	if err != nil {
		return result, err
	}
	scanned := 0
	for _, schema := range schemas {
		tables, err := d.dialect.Tables(ctx, d.sql, schema)
		if err != nil {
			return result, err
		}
		for _, table := range tables {
			if scanned >= maxSearchTables {
				result.Truncated = true
				return result, nil
			}
			scanned++
			if strings.Contains(strings.ToLower(table.Name), query) {
				if len(result.Hits) >= MaxSearchHits {
					result.Truncated = true
					return result, nil
				}
				result.Hits = append(result.Hits, Hit{Schema: schema, Table: table.Name, View: table.View})
			}
			columns, err := d.dialect.Columns(ctx, d.sql, table)
			if err != nil {
				return result, err
			}
			for _, column := range columns {
				if !strings.Contains(strings.ToLower(column.Name), query) {
					continue
				}
				if len(result.Hits) >= MaxSearchHits {
					result.Truncated = true
					return result, nil
				}
				result.Hits = append(result.Hits, Hit{Schema: schema, Table: table.Name, Column: column.Name, View: table.View})
			}
		}
	}
	return result, nil
}
