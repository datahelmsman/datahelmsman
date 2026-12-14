package snippet

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hostile has every character that could break out of a string literal.
const hostile = `{"name": "O'Reilly \"x\" ` + "`tick`" + ` \\ $HOME \u2028 end", "n": {"$gt": 5}}`

func mongoSpecs() []MongoSpec {
	return []MongoSpec{
		{Database: "db", Collection: "people"},
		{Database: "d'b", Collection: `c"o`, Filter: hostile, Projection: `{"a": 1}`, Sort: `{"age": -1, "name": 1}`, Limit: 10},
		{Database: "db", Collection: "people", Pipeline: `[{"$match": {"a": "it's"}}, {"$group": {"_id": "$b"}}]`},
	}
}

func sqlSpecs() []SQLSpec {
	var specs []SQLSpec
	for _, kind := range []string{"postgres", "mysql", "mariadb", "mssql", "sqlite"} {
		specs = append(specs,
			SQLSpec{Kind: kind, Statement: `SELECT * FROM "t" LIMIT 10`},
			SQLSpec{Kind: kind, Statement: "SELECT * FROM `t` WHERE name = 'O''Reilly \"x\" \\ $HOME' ORDER BY id"},
		)
	}
	return specs
}

func TestEveryLanguageRendersEverySpec(t *testing.T) {
	for _, language := range Languages {
		for _, spec := range mongoSpecs() {
			code, ok := Mongo(language.ID, spec)
			if !ok || strings.TrimSpace(code) == "" {
				t.Errorf("mongo %s: no code for %+v", language.ID, spec)
			}
			if strings.Contains(code, "%!") {
				t.Errorf("mongo %s: formatting error in\n%s", language.ID, code)
			}
		}
		for _, spec := range sqlSpecs() {
			code, ok := SQL(language.ID, spec)
			if !ok || strings.TrimSpace(code) == "" {
				t.Errorf("sql %s/%s: no code", language.ID, spec.Kind)
			}
			if strings.Contains(code, "%!") || strings.Contains(code, "%%") {
				t.Errorf("sql %s/%s: formatting error in\n%s", language.ID, spec.Kind, code)
			}
		}
	}
	if _, ok := Mongo("cobol", MongoSpec{}); ok {
		t.Error("unknown language accepted")
	}
	if _, ok := SQL(Go, SQLSpec{Kind: "oracle"}); ok {
		t.Error("unknown engine accepted")
	}
	if !Known("php") || Known("cobol") {
		t.Error("Known is wrong")
	}
}

func TestMongoSnippetContent(t *testing.T) {
	spec := mongoSpecs()[1]
	want := map[string][]string{
		Go:         {"SetLimit(10)", "SetSort(sort)", "SetProjection(projection)", "os.Getenv(\"MONGODB_URI\")", "bson.UnmarshalExtJSON"},
		Python:     {"json_util.loads", ".limit(10)", "collection.find(filter, projection)", `os.environ["MONGODB_URI"]`},
		Java:       {"BsonDocument.parse", ".limit(10)", ".sort(", "System.getenv(\"MONGODB_URI\")"},
		PHP:        {"Document::fromJSON", "$options['limit'] = 10;", "getenv('MONGODB_URI')"},
		TypeScript: {"import { MongoClient }", "EJSON.parse", "limit: 10", "process.env.MONGODB_URI!"},
		JavaScript: {"require(\"mongodb\")", "EJSON.parse", "limit: 10", "process.env.MONGODB_URI)"},
	}
	for language, needles := range want {
		code, _ := Mongo(language, spec)
		for _, needle := range needles {
			if !strings.Contains(code, needle) {
				t.Errorf("%s lacks %q:\n%s", language, needle, code)
			}
		}
	}
	code, _ := Mongo(Python, mongoSpecs()[2])
	if !strings.Contains(code, "collection.aggregate(pipeline)") || strings.Contains(code, "find(") {
		t.Errorf("pipeline snippet:\n%s", code)
	}
}

func TestSnippetsNeverContainCredentials(t *testing.T) {
	for _, language := range Languages {
		code, _ := Mongo(language.ID, mongoSpecs()[0])
		if strings.Contains(code, "mongodb://user:password@") && !strings.Contains(code, "// MONGODB_URI") && !strings.Contains(code, "# MONGODB_URI") {
			t.Errorf("%s: example URI outside a comment", language.ID)
		}
	}
}

// TestGeneratedGoParses is a real syntax check of the Go output.
func TestGeneratedGoParses(t *testing.T) {
	var sources []string
	for _, spec := range mongoSpecs() {
		code, _ := Mongo(Go, spec)
		sources = append(sources, code)
	}
	for _, spec := range sqlSpecs() {
		code, _ := SQL(Go, spec)
		sources = append(sources, code)
	}
	for _, source := range sources {
		if _, err := parser.ParseFile(token.NewFileSet(), "snippet.go", source, parser.AllErrors); err != nil {
			t.Errorf("%v\n%s", err, source)
		}
	}
}

// TestGeneratedCodeCompilesWithTools checks the other languages with whatever
// interpreters happen to be installed.
func TestGeneratedCodeCompilesWithTools(t *testing.T) {
	type tool struct {
		language, extension, binary string
		args                        func(path string) []string
	}
	tools := []tool{
		{Python, ".py", "python3", func(path string) []string {
			return []string{"-I", "-c", "import ast,sys;ast.parse(open(sys.argv[1]).read())", path}
		}},
		{PHP, ".php", "php", func(path string) []string { return []string{"-l", path} }},
		{JavaScript, ".js", "node", func(path string) []string { return []string{"--check", path} }},
	}
	ran := 0
	for _, tool := range tools {
		binary, err := exec.LookPath(tool.binary)
		if err != nil {
			continue
		}
		ran++
		dir := t.TempDir()
		check := func(name, code string) {
			path := filepath.Join(dir, name+tool.extension)
			if err := os.WriteFile(path, []byte(code), 0o600); err != nil {
				t.Fatal(err)
			}
			if output, err := exec.Command(binary, tool.args(path)...).CombinedOutput(); err != nil { //nolint:gosec // test tools
				t.Errorf("%s %s: %v\n%s\n%s", tool.binary, name, err, output, code)
			}
		}
		for index, spec := range mongoSpecs() {
			code, _ := Mongo(tool.language, spec)
			check("mongo"+string(rune('a'+index)), code)
		}
		for index, spec := range sqlSpecs() {
			code, _ := SQL(tool.language, spec)
			check("sql"+string(rune('a'+index)), code)
		}
	}
	if ran == 0 {
		t.Skip("no python3, php or node installed")
	}
}
