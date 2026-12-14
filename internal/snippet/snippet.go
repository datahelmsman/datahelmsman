// Package snippet generates example programs that run the query the user is
// looking at: MongoDB with the official drivers, SQL with each language's usual
// database library. The programs read their connection settings from the
// environment, so no credentials ever appear in a snippet.
package snippet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Language identifiers, in display order.
const (
	Go         = "go"
	Java       = "java"
	Python     = "python"
	PHP        = "php"
	TypeScript = "typescript"
	JavaScript = "javascript"
)

// Language names a target language.
type Language struct {
	ID, Label string
}

// Languages lists the supported languages in display order.
var Languages = []Language{
	{Go, "Go"}, {Java, "Java"}, {Python, "Python"}, {PHP, "PHP"}, {TypeScript, "TypeScript"}, {JavaScript, "JavaScript"},
}

// Known reports whether id is a supported language.
func Known(id string) bool {
	for _, language := range Languages {
		if language.ID == id {
			return true
		}
	}
	return false
}

// writer collects lines of code.
type writer struct{ buf bytes.Buffer }

func (w *writer) line(format string, args ...any) *writer {
	text := format
	if len(args) > 0 {
		text = fmt.Sprintf(format, args...)
	}
	w.buf.WriteString(text)
	w.buf.WriteByte('\n')
	return w
}

func (w *writer) String() string { return w.buf.String() }

// jsonQuote returns a string literal that is valid in Python, JavaScript,
// TypeScript and Java source: JSON string syntax without HTML escaping.
func jsonQuote(text string) string {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(text)
	quoted := strings.TrimSuffix(out.String(), "\n")
	// U+2028 and U+2029 are legal in JSON but ended lines in older JavaScript.
	quoted = strings.NewReplacer(" ", ` `, " ", ` `).Replace(quoted)
	return quoted
}

// goQuote returns a Go interpreted string literal.
func goQuote(text string) string { return strconv.Quote(text) }

// phpQuote returns a single-quoted PHP string, where only \ and ' are special.
func phpQuote(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(text) + "'"
}
