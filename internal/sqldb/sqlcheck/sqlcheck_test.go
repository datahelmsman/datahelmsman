package sqlcheck

import (
	"errors"
	"strings"
	"testing"
)

func TestTokenizeRoundTrips(t *testing.T) {
	cases := []struct {
		src  string
		opts Options
	}{
		{`SELECT 'it''s', "a""b" FROM t -- tail`, Options{}},
		{`SELECT /* a /* nested */ b */ 1`, Options{DollarQuotes: true}},
		{`SELECT $$a;b$$, $tag$x$$y$tag$, $1`, Options{DollarQuotes: true}},
		{`SELECT E'a\'b;', 'c'`, Options{DollarQuotes: true}},
		{"SELECT `a``b`, 'x\\'y'", Options{Backticks: true}},
		{`SELECT [a b] FROM [t]`, Options{Brackets: true}},
		{`SELECT 1.5e3, ünï FROM t`, Options{}},
	}
	for _, test := range cases {
		tokens, err := Tokenize(test.src, test.opts)
		if err != nil {
			t.Errorf("%q: %v", test.src, err)
			continue
		}
		var joined strings.Builder
		for _, token := range tokens {
			joined.WriteString(token.Text)
		}
		if joined.String() != test.src {
			t.Errorf("%q: round trip gave %q", test.src, joined.String())
		}
	}
}

func TestTokenizeStringsHideSemicolons(t *testing.T) {
	tokens, err := Tokenize(`a = ';' AND b = $$;$$`, Options{DollarQuotes: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		if token.Kind == Punct && token.Text == ";" {
			t.Fatalf("semicolon inside a string leaked: %+v", tokens)
		}
	}
}

func TestTokenizeUnterminated(t *testing.T) {
	for _, src := range []string{`'abc`, `"abc`, `/* x`, `$$ x`, `E'a\'`} {
		if _, err := Tokenize(src, Options{DollarQuotes: true}); !errors.Is(err, ErrUnterminated) {
			t.Errorf("%q: %v", src, err)
		}
	}
}

func TestFragment(t *testing.T) {
	good := []string{
		"", `id > 5`, `name = 'a;b'`, `name LIKE '%DROP TABLE%'`, `"update" = 1`, `id IN (SELECT id FROM other)`,
		`created > now() - interval '1 day'`, `x = $$a;b$$`,
	}
	for _, text := range good {
		if err := Fragment(text, Options{DollarQuotes: true}, false); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	bad := []string{
		`1=1; DROP TABLE users`, `1=1 -- x`, `1=1 /* x */`, `1=1) UNION SELECT 1 WHERE (1=1`, `(1=1`, `1=1)`,
		`id = 1 OR 1 IN (SELECT 1 INTO t2)`, `x = 'unterminated`, `pg_sleep(1) AND UPDATE`, `1=1 AND delete`,
	}
	for _, text := range bad {
		if err := Fragment(text, Options{DollarQuotes: true}, false); !errors.Is(err, ErrFragment) {
			t.Errorf("%q: want ErrFragment, got %v", text, err)
		}
	}
}

func TestFragmentOrder(t *testing.T) {
	if err := Fragment(`name DESC, (SELECT 1 LIMIT 1)`, Options{}, true); err != nil {
		t.Errorf("limit inside parentheses: %v", err)
	}
	for _, text := range []string{`id LIMIT 5`, `id UNION SELECT 1`, `id OFFSET 3`, `id FOR UPDATE`} {
		if err := Fragment(text, Options{}, true); !errors.Is(err, ErrFragment) {
			t.Errorf("%q: want ErrFragment, got %v", text, err)
		}
	}
}

func FuzzTokenize(f *testing.F) {
	for _, seed := range []string{`SELECT 'a'`, `$a$x$a$`, `/* /* */`, `E'\'`, "`a`", `[a]`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for _, opts := range []Options{{}, {DollarQuotes: true}, {Backticks: true}, {Brackets: true}} {
			tokens, err := Tokenize(src, opts)
			if err != nil {
				continue
			}
			var joined strings.Builder
			for _, token := range tokens {
				joined.WriteString(token.Text)
			}
			if joined.String() != src {
				t.Fatalf("round trip %q -> %q", src, joined.String())
			}
		}
	})
}

func TestSplitAndClassify(t *testing.T) {
	cases := []struct {
		script string
		opts   Options
		want   []StatementKind
		texts  []string
	}{
		{`SELECT 1; SELECT ';'; -- done`, Options{}, []StatementKind{KindSelect, KindSelect}, []string{"SELECT 1", "SELECT ';'"}},
		{"  \n;; /* only a comment */ ;", Options{}, nil, nil},
		{`INSERT INTO t VALUES (1) RETURNING id; UPDATE t SET a=1 WHERE id=1`, Options{}, []StatementKind{KindInsert, KindUpdate}, nil},
		{`WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x`, Options{DollarQuotes: true}, []StatementKind{KindDelete}, nil},
		{`WITH x AS (SELECT 1) SELECT * FROM x`, Options{}, []StatementKind{KindSelect}, nil},
		{`SELECT * INTO copy FROM t`, Options{}, []StatementKind{KindDDL}, nil},
		{`SELECT (SELECT 1 INTO x)`, Options{}, []StatementKind{KindSelect}, nil},
		{`EXPLAIN SELECT 1; EXPLAIN ANALYZE DELETE FROM t; EXPLAIN (ANALYZE, BUFFERS) SELECT 1`, Options{}, []StatementKind{KindExplain, KindDelete, KindSelect}, nil},
		{`BEGIN; SET x = 1; COMMIT; DROP TABLE t; PRAGMA table_info(t); CALL p()`, Options{}, []StatementKind{KindTx, KindSession, KindTx, KindDDL, KindShow, KindOther}, nil},
		{`CREATE FUNCTION f() RETURNS int AS $$ SELECT 1; SELECT 2; $$ LANGUAGE sql; SELECT f()`, Options{DollarQuotes: true}, []StatementKind{KindDDL, KindSelect}, nil},
		{`CREATE TRIGGER tr AFTER INSERT ON t BEGIN UPDATE c SET n = n + 1; INSERT INTO log VALUES (1); END; SELECT 1`, Options{}, []StatementKind{KindDDL, KindSelect}, nil},
		{`select 1 ; Select 2`, Options{}, []StatementKind{KindSelect, KindSelect}, nil},
	}
	for _, test := range cases {
		statements, err := Split(test.script, test.opts)
		if err != nil {
			t.Errorf("%q: %v", test.script, err)
			continue
		}
		var got []StatementKind
		for _, statement := range statements {
			got = append(got, statement.Kind)
		}
		if len(got) != len(test.want) {
			t.Errorf("%q: kinds %v, want %v", test.script, got, test.want)
			continue
		}
		for index := range got {
			if got[index] != test.want[index] {
				t.Errorf("%q: statement %d is %v, want %v", test.script, index, got[index], test.want[index])
			}
		}
		for index, text := range test.texts {
			if statements[index].Text != text {
				t.Errorf("%q: text %q, want %q", test.script, statements[index].Text, text)
			}
		}
	}
	if statements, _ := Split(`INSERT INTO t VALUES (1) RETURNING id`, Options{}); !statements[0].Returning {
		t.Error("RETURNING not detected")
	}
	if _, err := Split(`SELECT 'open`, Options{}); err == nil {
		t.Error("unterminated string accepted")
	}
}

func TestWarnings(t *testing.T) {
	warn := func(script string) int {
		statements, err := Split(script, Options{})
		if err != nil || len(statements) != 1 {
			t.Fatalf("%q: %v %v", script, statements, err)
		}
		return len(statements[0].Warnings)
	}
	for script, want := range map[string]int{
		`DELETE FROM t`: 1, `DELETE FROM t WHERE id = 1`: 0, `UPDATE t SET a = 1`: 1, `UPDATE t SET a = 1 WHERE b = 2`: 0,
		`DELETE FROM t WHERE id IN (SELECT 1)`: 0, `DELETE FROM t USING (SELECT 1 WHERE true) s`: 1,
		`DROP TABLE t`: 1, `TRUNCATE t`: 1, `ALTER TABLE t DROP COLUMN c`: 1, `ALTER TABLE t ADD COLUMN c int`: 0,
		`SELECT 1`: 0, `INSERT INTO t VALUES (1)`: 0, `CREATE TABLE t (a int)`: 0,
	} {
		if got := warn(script); got != want {
			t.Errorf("%q: %d warnings, want %d", script, got, want)
		}
	}
}

func FuzzSplit(f *testing.F) {
	for _, seed := range []string{`SELECT 1; SELECT 2`, `CREATE TRIGGER t BEGIN SELECT 1; END;`, `$$;$$`, `WITH a AS (DELETE FROM t) SELECT 1`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, script string) {
		statements, err := Split(script, Options{DollarQuotes: true})
		if err != nil {
			return
		}
		for _, statement := range statements {
			if statement.Text == "" || statement.Offset < 0 || statement.Offset+len(statement.Text) > len(script) || script[statement.Offset:statement.Offset+len(statement.Text)] != statement.Text {
				t.Fatalf("bad statement %+v in %q", statement, script)
			}
		}
	})
}

func TestFragmentSequencesAndHashComments(t *testing.T) {
	if err := Fragment("id = NEXT VALUE FOR s", Options{Brackets: true}, false); err == nil {
		t.Error("NEXT VALUE FOR advances a sequence")
	}
	if err := Fragment("next = 1 AND value = 2", Options{Brackets: true}, false); err != nil {
		t.Errorf("separate words are fine: %v", err)
	}
	if err := Fragment("a = 1 # note", Options{Backticks: true}, false); err == nil {
		t.Error("# starts a MySQL comment")
	}
	if err := Fragment("a = 1 # note", Options{}, false); err != nil {
		t.Errorf("# is an ordinary character elsewhere: %v", err)
	}
	if _, err := Tokenize("SELECT 1 /*M!100100 , 2 */", Options{Backticks: true}); !errors.Is(err, ErrExecutableComment) {
		t.Errorf("MariaDB executable comment: %v", err)
	}
}
