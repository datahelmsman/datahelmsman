package bsonfmt

import (
	"testing"
)

func TestParseJSONLines(t *testing.T) {
	t.Parallel()

	documents, err := ParseJSONLines([]byte("{\"_id\": 1}\n\n{\"_id\": 2, \"tags\": [\"a\"]}\n"))
	if err != nil {
		t.Fatalf("ParseJSONLines() error = %v", err)
	}
	if len(documents) != 2 {
		t.Fatalf("documents = %d, want 2", len(documents))
	}
	if id, _ := documents[0].Lookup("_id").Int32OK(); id != 1 {
		t.Fatalf("first _id = %v", id)
	}

	if _, err := ParseJSONLines([]byte("{\"_id\": 1}\nnot json\n")); err == nil {
		t.Fatal("invalid line parsed")
	}
	if _, err := ParseJSONLines([]byte("")); err == nil {
		t.Fatal("empty input parsed")
	}
	if _, err := ParseJSONLines([]byte("[]")); err == nil {
		t.Fatal("non-document line parsed")
	}
}

func TestParseCSVInfersTypes(t *testing.T) {
	t.Parallel()

	documents, err := ParseCSV([]byte("name,age,active,score\nAda,36,true,1.5\n"))
	if err != nil {
		t.Fatalf("ParseCSV() error = %v", err)
	}
	if len(documents) != 1 {
		t.Fatalf("documents = %d, want 1", len(documents))
	}
	document := documents[0]
	if name, _ := document.Lookup("name").StringValueOK(); name != "Ada" {
		t.Fatalf("name = %v", name)
	}
	if age, _ := document.Lookup("age").Int64OK(); age != 36 {
		t.Fatalf("age = %v", age)
	}
	if active, _ := document.Lookup("active").BooleanOK(); !active {
		t.Fatal("active is not boolean true")
	}
	if score, _ := document.Lookup("score").DoubleOK(); score != 1.5 {
		t.Fatalf("score = %v", score)
	}

	// Quoted values with separators stay intact.
	documents, err = ParseCSV([]byte("notes\n\"a, b\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if notes, _ := documents[0].Lookup("notes").StringValueOK(); notes != "a, b" {
		t.Fatalf("quoted value = %q", notes)
	}

	for _, invalid := range []string{"", "only header", "a,b\n1"} {
		if _, err := ParseCSV([]byte(invalid)); err == nil {
			t.Fatalf("ParseCSV(%q) succeeded", invalid)
		}
	}
}
