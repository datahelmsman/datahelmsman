package sqldb

import (
	"fmt"
	"sort"
	"strings"
)

// Change is one difference between two schemas. Left is the schema the
// comparison starts from, Right the one it is compared with.
type Change struct {
	// Kind is one of the Change* constants.
	Kind          string
	Table, Column string
	// Detail describes a change, e.g. "integer → bigint".
	Detail string
}

// Kinds of Change.
const (
	ChangeTableOnlyLeft   = "table only on the left"
	ChangeTableOnlyRight  = "table only on the right"
	ChangeColumnOnlyLeft  = "column only on the left"
	ChangeColumnOnlyRight = "column only on the right"
	ChangeColumn          = "column differs"
	ChangeKeyOnlyLeft     = "foreign key only on the left"
	ChangeKeyOnlyRight    = "foreign key only on the right"
)

// DiffGraphs compares the base tables of two schemas by name, ignoring case.
// Column types are compared case-insensitively as text, so two engines will
// report differences that are only notation.
func DiffGraphs(left, right SchemaGraph) []Change {
	index := func(graph SchemaGraph) map[string]TableInfo {
		tables := make(map[string]TableInfo, len(graph.Tables))
		for _, info := range graph.Tables {
			tables[strings.ToLower(info.Table.Name)] = info
		}
		return tables
	}
	l, r := index(left), index(right)
	names := map[string]bool{}
	for name := range l {
		names[name] = true
	}
	for name := range r {
		names[name] = true
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	var changes []Change
	for _, name := range sorted {
		a, inLeft := l[name]
		b, inRight := r[name]
		switch {
		case inLeft && !inRight:
			changes = append(changes, Change{Kind: ChangeTableOnlyLeft, Table: a.Table.Name})
		case !inLeft && inRight:
			changes = append(changes, Change{Kind: ChangeTableOnlyRight, Table: b.Table.Name})
		default:
			changes = append(changes, diffTable(a, b)...)
		}
	}
	return changes
}

func diffTable(a, b TableInfo) []Change {
	var changes []Change
	columns := func(info TableInfo) map[string]Column {
		m := make(map[string]Column, len(info.Columns))
		for _, column := range info.Columns {
			m[strings.ToLower(column.Name)] = column
		}
		return m
	}
	l, r := columns(a), columns(b)
	for _, column := range a.Columns {
		other, ok := r[strings.ToLower(column.Name)]
		if !ok {
			changes = append(changes, Change{Kind: ChangeColumnOnlyLeft, Table: a.Table.Name, Column: column.Name, Detail: column.Type})
			continue
		}
		if detail := columnDetail(column, other); detail != "" {
			changes = append(changes, Change{Kind: ChangeColumn, Table: a.Table.Name, Column: column.Name, Detail: detail})
		}
	}
	for _, column := range b.Columns {
		if _, ok := l[strings.ToLower(column.Name)]; !ok {
			changes = append(changes, Change{Kind: ChangeColumnOnlyRight, Table: a.Table.Name, Column: column.Name, Detail: column.Type})
		}
	}
	keys := func(info TableInfo) map[string]string {
		m := map[string]string{}
		for _, key := range info.ForeignKeys {
			text := fmt.Sprintf("(%s) → %s(%s)", strings.Join(key.Columns, ", "), key.RefTable, strings.Join(key.RefColumns, ", "))
			m[strings.ToLower(text)] = text
		}
		return m
	}
	lk, rk := keys(a), keys(b)
	for _, id := range sortedKeys(lk) {
		if _, ok := rk[id]; !ok {
			changes = append(changes, Change{Kind: ChangeKeyOnlyLeft, Table: a.Table.Name, Detail: lk[id]})
		}
	}
	for _, id := range sortedKeys(rk) {
		if _, ok := lk[id]; !ok {
			changes = append(changes, Change{Kind: ChangeKeyOnlyRight, Table: a.Table.Name, Detail: rk[id]})
		}
	}
	return changes
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// columnDetail lists how two columns differ, empty when they match.
func columnDetail(a, b Column) string {
	var parts []string
	if !strings.EqualFold(a.Type, b.Type) {
		parts = append(parts, a.Type+" → "+b.Type)
	}
	if a.Nullable != b.Nullable {
		parts = append(parts, nullText(a.Nullable)+" → "+nullText(b.Nullable))
	}
	if (a.PK > 0) != (b.PK > 0) {
		parts = append(parts, pkText(a.PK)+" → "+pkText(b.PK))
	}
	if defaultText(a.Default) != defaultText(b.Default) {
		parts = append(parts, "default "+defaultText(a.Default)+" → "+defaultText(b.Default))
	}
	return strings.Join(parts, "; ")
}

func nullText(nullable bool) string {
	if nullable {
		return "NULL"
	}
	return "NOT NULL"
}

func pkText(position int) string {
	if position > 0 {
		return "primary key"
	}
	return "not in the key"
}

func defaultText(value *string) string {
	if value == nil {
		return "none"
	}
	return *value
}
