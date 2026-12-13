package sqldb

import "errors"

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
}

// TableInfo is the structure of one table or view.
type TableInfo struct {
	Table       Table
	Columns     []Column
	Indexes     []Index
	ForeignKeys []ForeignKey
	// DDL recreates the table (and its indexes) as SQL text.
	DDL string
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
