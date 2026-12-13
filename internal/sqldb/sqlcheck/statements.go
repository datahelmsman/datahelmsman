package sqlcheck

import (
	"strings"
)

// StatementKind says what a statement does, judged from its leading words.
type StatementKind int

// Statement kinds. Anything the classifier does not recognise is KindOther,
// which is treated like a write.
const (
	KindOther   StatementKind = iota
	KindSelect                // SELECT, VALUES, WITH … SELECT
	KindExplain               // EXPLAIN without ANALYZE
	KindShow                  // SHOW, DESCRIBE, PRAGMA
	KindInsert
	KindUpdate
	KindDelete
	KindDDL     // CREATE, ALTER, DROP, TRUNCATE, GRANT, SELECT … INTO, …
	KindTx      // BEGIN, COMMIT, ROLLBACK, SAVEPOINT
	KindSession // SET, RESET, USE
)

func (k StatementKind) String() string {
	return [...]string{"other", "select", "explain", "show", "insert", "update", "delete", "ddl", "transaction", "session"}[k]
}

// ReadOnly reports whether statements of this kind never change data or
// session state.
func (k StatementKind) ReadOnly() bool {
	return k == KindSelect || k == KindExplain || k == KindShow
}

// ReturnsRows reports whether the statement normally yields a result set.
func (k StatementKind) ReturnsRows() bool { return k.ReadOnly() }

// Statement is one statement of a script.
type Statement struct {
	// Text is the statement without its terminating semicolon.
	Text string
	// Offset is the byte offset of Text within the script.
	Offset int
	Kind   StatementKind
	// Returning is true when a write statement has a RETURNING or OUTPUT
	// clause and therefore also yields rows.
	Returning bool
	// Warnings lists dangerous properties, shown before running.
	Warnings []string
	// Keywords holds the bare words of the statement in upper case, outside
	// strings and quoted identifiers, in order of appearance.
	Keywords []string
}

// Split cuts a script into statements at semicolons that are not inside
// strings, identifiers, comments or CREATE TRIGGER bodies, and classifies
// each one. Empty statements and comment-only parts are dropped.
func Split(script string, opts Options) ([]Statement, error) {
	tokens, err := Tokenize(script, opts)
	if err != nil {
		return nil, err
	}
	var statements []Statement
	start := 0 // index of the first token of the current statement
	flush := func(end int) {
		significant := significantTokens(tokens[start:end])
		if len(significant) == 0 {
			return
		}
		first, last := significant[0], significant[len(significant)-1]
		statement := Statement{Text: script[first.Pos : last.Pos+len(last.Text)], Offset: first.Pos}
		statement.Kind, statement.Returning = Classify(significant)
		statement.Warnings = Warnings(statement.Kind, significant)
		for _, token := range significant {
			if token.Kind == Word {
				statement.Keywords = append(statement.Keywords, strings.ToUpper(token.Text))
			}
		}
		statements = append(statements, statement)
	}
	inTrigger := false
	var words []string // significant words of the current statement, upper case
	for index, token := range tokens {
		switch {
		case token.Kind == Space || token.Kind == Comment:
		case token.Kind == Word:
			words = append(words, strings.ToUpper(token.Text))
			if len(words) <= 3 && isTriggerStart(words) {
				inTrigger = true
			}
		case token.Kind == Punct && token.Text == ";":
			if inTrigger && words[len(words)-1] != "END" {
				continue
			}
			flush(index)
			start, words, inTrigger = index+1, nil, false
		default:
			words = append(words, "")
		}
	}
	flush(len(tokens))
	return statements, nil
}

func isTriggerStart(words []string) bool {
	if len(words) < 2 || words[0] != "CREATE" {
		return false
	}
	for _, word := range words[1:] {
		switch word {
		case "TRIGGER":
			return true
		case "TEMP", "TEMPORARY", "OR", "REPLACE", "CONSTRAINT":
		default:
			return false
		}
	}
	return false
}

func significantTokens(tokens []Token) []Token {
	var out []Token
	for _, token := range tokens {
		if token.Kind != Space && token.Kind != Comment {
			out = append(out, token)
		}
	}
	return out
}

func upperWord(token Token) string {
	if token.Kind != Word {
		return ""
	}
	return strings.ToUpper(token.Text)
}

// Classify decides what a statement does. tokens must be significant tokens
// (no spaces or comments) of exactly one statement.
func Classify(tokens []Token) (kind StatementKind, returning bool) {
	if len(tokens) == 0 {
		return KindOther, false
	}
	returning = hasWord(tokens, "RETURNING") || hasWord(tokens, "OUTPUT")
	switch first := upperWord(tokens[0]); first {
	case "SELECT":
		if hasTopLevelWord(tokens, "INTO") {
			return KindDDL, false // SELECT … INTO creates a table
		}
		return KindSelect, false
	case "VALUES", "TABLE":
		return KindSelect, false
	case "WITH":
		// Data-modifying CTEs hide inside parentheses, so look everywhere.
		for _, token := range tokens {
			switch upperWord(token) {
			case "INSERT", "REPLACE":
				return KindInsert, returning
			case "UPDATE", "MERGE":
				return KindUpdate, returning
			case "DELETE":
				return KindDelete, returning
			}
		}
		return KindSelect, false
	case "INSERT", "REPLACE":
		return KindInsert, returning
	case "UPDATE", "MERGE":
		return KindUpdate, returning
	case "DELETE":
		return KindDelete, returning
	case "CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME", "COMMENT", "GRANT", "REVOKE", "VACUUM",
		"REINDEX", "ANALYZE", "ANALYSE", "CLUSTER", "REFRESH", "ATTACH", "DETACH", "OPTIMIZE", "LOCK", "COPY", "LOAD":
		return KindDDL, false
	case "BEGIN", "START", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "END", "ABORT":
		return KindTx, false
	case "SET", "RESET", "USE", "DISCARD", "LISTEN", "UNLISTEN", "NOTIFY":
		return KindSession, false
	case "SHOW", "DESCRIBE", "DESC", "PRAGMA":
		return KindShow, false
	case "EXPLAIN":
		if !hasWord(tokens, "ANALYZE") && !hasWord(tokens, "ANALYSE") {
			return KindExplain, false
		}
		// EXPLAIN ANALYZE runs the statement: judge the inner statement.
		for index := 1; index < len(tokens); index++ {
			switch upperWord(tokens[index]) {
			case "SELECT", "WITH", "VALUES", "INSERT", "UPDATE", "DELETE", "MERGE", "CREATE", "REPLACE":
				inner, _ := Classify(tokens[index:])
				return inner, false
			}
		}
		return KindOther, false
	}
	return KindOther, false
}

func hasWord(tokens []Token, word string) bool {
	for _, token := range tokens {
		if upperWord(token) == word {
			return true
		}
	}
	return false
}

// hasTopLevelWord looks for word outside any parentheses.
func hasTopLevelWord(tokens []Token, word string) bool {
	depth := 0
	for _, token := range tokens {
		switch {
		case token.Kind == Punct && token.Text == "(":
			depth++
		case token.Kind == Punct && token.Text == ")":
			depth--
		case depth == 0 && upperWord(token) == word:
			return true
		}
	}
	return false
}

// Warnings lists reasons to ask for confirmation before running a statement.
func Warnings(kind StatementKind, tokens []Token) []string {
	var warnings []string
	switch kind {
	case KindDelete:
		if !hasTopLevelWord(tokens, "WHERE") {
			warnings = append(warnings, "DELETE without WHERE removes every row")
		}
	case KindUpdate:
		if upperWord(tokens[0]) == "UPDATE" && !hasTopLevelWord(tokens, "WHERE") {
			warnings = append(warnings, "UPDATE without WHERE changes every row")
		}
	case KindDDL:
		switch upperWord(tokens[0]) {
		case "DROP":
			warnings = append(warnings, "DROP removes the object and its data")
		case "TRUNCATE":
			warnings = append(warnings, "TRUNCATE removes every row")
		case "ALTER":
			if hasWord(tokens, "DROP") {
				warnings = append(warnings, "ALTER … DROP removes a column or constraint")
			}
		}
	}
	return warnings
}
