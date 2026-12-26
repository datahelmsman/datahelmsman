package sqldb

import (
	"context"
	"errors"
	"fmt"
)

// Column describes one table column as the explorer shows it.
type Column struct {
	Name     string
	Type     string
	Nullable bool
	// Default is the default expression, nil when there is none.
	Default *string
	// PK is the 1-based position in the primary key, 0 when not part of it.
	PK int
	// Extra carries engine specific notes such as "GENERATED ALWAYS AS IDENTITY".
	Extra string
}

// Index is an index with a ready-to-show definition.
type Index struct {
	Name       string
	Unique     bool
	Definition string
}

// ForeignKey is a foreign key constraint with a ready-to-show definition.
type ForeignKey struct {
	Name       string
	Definition string
	// Columns are the constrained columns, RefSchema.RefTable the referenced
	// table and RefColumns its columns, in matching order. RefColumns is empty
	// when the constraint refers to the primary key without naming it (SQLite).
	Columns    []string
	RefSchema  string
	RefTable   string
	RefColumns []string
}

// TableInfo is the structure of one table or view.
type TableInfo struct {
	Table       Table
	Columns     []Column
	Indexes     []Index
	ForeignKeys []ForeignKey
	// DDL recreates the table (and its indexes) as SQL text.
	DDL string
	// into is the schema a copy inserts the rows into, when another.
	into string
}

// PrimaryKey returns the primary key columns in key order.
func (t TableInfo) PrimaryKey() []Column {
	var key []Column
	for position := 1; ; position++ {
		found := false
		for _, column := range t.Columns {
			if column.PK == position {
				key = append(key, column)
				found = true
			}
		}
		if !found {
			return key
		}
	}
}

// ErrNotFound reports an unknown schema, table or column.
var ErrNotFound = errors.New("not found")

// ErrBadFilter reports a WHERE or ORDER BY text that is refused or that the
// server rejects. Its message is meant for the user.
var ErrBadFilter = errors.New("invalid filter")

// column finds a column by name.
func (t TableInfo) column(name string) (Column, bool) {
	for _, column := range t.Columns {
		if column.Name == name {
			return column, true
		}
	}
	return Column{}, false
}

// Reference is a foreign key of another table that points at a table.
type Reference struct {
	Schema, Table string
	Key           ForeignKey
}

// maxReferenceScan bounds how many tables ReferencedBy inspects.
const maxReferenceScan = 500

// ReferencedBy lists the foreign keys of the tables in the same schema that
// point at the given table. Keys from other schemas are not found.
func (d *DB) ReferencedBy(ctx context.Context, schema, table string) ([]Reference, error) {
	tables, err := d.dialect.Tables(ctx, d.sql, schema)
	if err != nil {
		return nil, err
	}
	var found bool
	for _, candidate := range tables {
		found = found || candidate.Name == table
	}
	if !found {
		return nil, fmt.Errorf("%w: table %q", ErrNotFound, table)
	}
	var references []Reference
	for index, candidate := range tables {
		if candidate.View || index >= maxReferenceScan {
			continue
		}
		keys, err := d.dialect.ForeignKeys(ctx, d.sql, candidate)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			if key.RefTable == table && key.RefSchema == schema {
				references = append(references, Reference{Schema: candidate.Schema, Table: candidate.Name, Key: key})
			}
		}
	}
	return references, nil
}

// MaxGraphTables bounds how many tables a diagram reads.
const MaxGraphTables = 120

// SchemaGraph holds the tables of one schema with their columns and foreign
// keys, for diagrams.
type SchemaGraph struct {
	Tables []TableInfo
	// Skipped counts tables left out because the schema has more than
	// MaxGraphTables.
	Skipped int
}

// Graph reads the base tables of a schema, views excluded.
func (d *DB) Graph(ctx context.Context, schema string) (SchemaGraph, error) {
	tables, err := d.dialect.Tables(ctx, d.sql, schema)
	if err != nil {
		return SchemaGraph{}, err
	}
	var graph SchemaGraph
	for _, table := range tables {
		if table.View {
			continue
		}
		if len(graph.Tables) == MaxGraphTables {
			graph.Skipped++
			continue
		}
		info := TableInfo{Table: table}
		if info.Columns, err = d.dialect.Columns(ctx, d.sql, table); err != nil {
			return SchemaGraph{}, err
		}
		if info.ForeignKeys, err = d.dialect.ForeignKeys(ctx, d.sql, table); err != nil {
			return SchemaGraph{}, err
		}
		graph.Tables = append(graph.Tables, info)
	}
	return graph, nil
}

// Vocabulary limits keep the completion list small enough to send to a browser.
const (
	maxVocabularyTables  = 1000
	maxVocabularyColumns = 300 // tables whose columns are listed
)

// Vocabulary is the table and column names of a database, for completion.
type Vocabulary struct {
	// Tables are the names of tables and views; with several schemas the
	// qualified names follow the bare ones.
	Tables []string
	// Columns maps a table name to its column names.
	Columns map[string][]string
}

// Vocabulary lists the names a user might type in a script.
func (d *DB) Vocabulary(ctx context.Context) (Vocabulary, error) {
	schemas, err := d.dialect.Schemas(ctx, d.sql)
	if err != nil {
		return Vocabulary{}, err
	}
	vocabulary := Vocabulary{Columns: map[string][]string{}}
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] && len(seen) < 2*maxVocabularyTables {
			seen[name] = true
			vocabulary.Tables = append(vocabulary.Tables, name)
		}
	}
	listed := 0
	for _, schema := range schemas {
		tables, err := d.dialect.Tables(ctx, d.sql, schema)
		if err != nil {
			return Vocabulary{}, err
		}
		for _, table := range tables {
			add(table.Name)
			if len(schemas) > 1 {
				add(schema + "." + table.Name)
			}
			if listed >= maxVocabularyColumns {
				continue
			}
			columns, err := d.dialect.Columns(ctx, d.sql, table)
			if err != nil {
				return Vocabulary{}, err
			}
			listed++
			names := make([]string, len(columns))
			for index, column := range columns {
				names[index] = column.Name
			}
			if _, taken := vocabulary.Columns[table.Name]; !taken {
				vocabulary.Columns[table.Name] = names
			}
			if len(schemas) > 1 {
				vocabulary.Columns[schema+"."+table.Name] = names
			}
		}
	}
	return vocabulary, nil
}
