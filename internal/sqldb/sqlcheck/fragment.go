package sqlcheck

import (
	"errors"
	"fmt"
	"strings"
)

// ErrFragment reports a filter or order fragment that is not allowed.
var ErrFragment = errors.New("not allowed in a filter")

// forbidden words can write, change the session or leave the query shape.
// A column with such a name must be quoted, which the tokenizer treats as an
// identifier rather than a word.
var forbidden = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "DROP": true, "ALTER": true, "CREATE": true,
	"TRUNCATE": true, "GRANT": true, "REVOKE": true, "ATTACH": true, "DETACH": true, "PRAGMA": true,
	"VACUUM": true, "REPLACE": true, "EXEC": true, "EXECUTE": true, "CALL": true, "COPY": true,
	"DO": true, "SET": true, "MERGE": true, "INTO": true, "LOCK": true, "LOAD": true, "HANDLER": true,
	"OUTFILE": true, "DUMPFILE": true, "OPENROWSET": true, "OPENQUERY": true, "XP_CMDSHELL": true,
}

// shapeWords change the surrounding statement when they appear at the top
// level of an ORDER BY fragment.
var shapeWords = map[string]bool{
	"LIMIT": true, "OFFSET": true, "FETCH": true, "FOR": true, "UNION": true, "INTERSECT": true,
	"EXCEPT": true, "WHERE": true, "GROUP": true, "HAVING": true, "WINDOW": true,
}

// Fragment checks text that a user typed into a WHERE or ORDER BY field
// before it is embedded in a query. It rejects statement separators,
// comments, write and session keywords, and unbalanced parentheses, so the
// fragment cannot end the statement or break out of the parentheses it is
// wrapped in. order additionally forbids clauses that would change the shape
// of the query. Empty text is allowed.
func Fragment(text string, opts Options, order bool) error {
	tokens, err := Tokenize(text, opts)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFragment, err)
	}
	depth := 0
	previous := ""
	for _, token := range tokens {
		if token.Kind == Space {
			continue
		}
		before := previous
		previous = strings.ToUpper(token.Text)
		switch token.Kind {
		case Comment:
			return fmt.Errorf("%w: comments", ErrFragment)
		case Punct:
			switch token.Text {
			case ";":
				return fmt.Errorf("%w: ;", ErrFragment)
			case "(":
				depth++
			case ")":
				depth--
				if depth < 0 {
					return fmt.Errorf("%w: unbalanced parentheses", ErrFragment)
				}
			}
		case Word:
			upper := strings.ToUpper(token.Text)
			if forbidden[upper] {
				return fmt.Errorf("%w: %s", ErrFragment, upper)
			}
			if upper == "VALUE" && before == "NEXT" { // NEXT VALUE FOR advances a sequence
				return fmt.Errorf("%w: NEXT VALUE", ErrFragment)
			}
			if order && depth == 0 && shapeWords[upper] {
				return fmt.Errorf("%w: %s", ErrFragment, upper)
			}
		}
	}
	if depth != 0 {
		return fmt.Errorf("%w: unbalanced parentheses", ErrFragment)
	}
	return nil
}
