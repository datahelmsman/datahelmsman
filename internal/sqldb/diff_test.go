package sqldb

import "testing"

func graphOf(tables ...TableInfo) SchemaGraph { return SchemaGraph{Tables: tables} }

func table(name string, columns ...Column) TableInfo {
	return TableInfo{Table: Table{Name: name}, Columns: columns}
}

func TestDiffGraphs(t *testing.T) {
	zero := "0"
	left := graphOf(
		table("users", Column{Name: "id", Type: "integer", PK: 1}, Column{Name: "name", Type: "text", Nullable: true}, Column{Name: "old", Type: "text"}),
		table("gone", Column{Name: "id", Type: "integer"}),
		table("same", Column{Name: "a", Type: "TEXT", Default: &zero}),
	)
	left.Tables[0].ForeignKeys = []ForeignKey{{Columns: []string{"id"}, RefTable: "p", RefColumns: []string{"id"}}}
	right := graphOf(
		table("Users", Column{Name: "id", Type: "bigint", PK: 1}, Column{Name: "NAME", Type: "text"}, Column{Name: "extra", Type: "int"}),
		table("new", Column{Name: "id", Type: "integer"}),
		table("same", Column{Name: "a", Type: "text", Default: &zero}),
	)
	got := map[string]string{}
	for _, change := range DiffGraphs(left, right) {
		got[change.Kind+"|"+change.Table+"|"+change.Column] = change.Detail
	}
	for key, detail := range map[string]string{
		ChangeTableOnlyLeft + "|gone|":         "",
		ChangeTableOnlyRight + "|new|":         "",
		ChangeColumn + "|users|id":             "integer → bigint",
		ChangeColumn + "|users|name":           "NULL → NOT NULL",
		ChangeColumnOnlyLeft + "|users|old":    "text",
		ChangeColumnOnlyRight + "|users|extra": "int",
		ChangeKeyOnlyLeft + "|users|":          "(id) → p(id)",
	} {
		if value, ok := got[key]; !ok || value != detail {
			t.Errorf("%s: got %q (present %v), want %q", key, value, ok, detail)
		}
		delete(got, key)
	}
	for key := range got {
		t.Errorf("unexpected change %s", key)
	}
}
