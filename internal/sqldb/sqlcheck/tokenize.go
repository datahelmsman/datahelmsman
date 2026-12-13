// Package sqlcheck inspects SQL text without a server: it splits text into
// tokens, checks user-supplied filter fragments and (later) classifies
// statements. It is deliberately small and dialect-aware only where quoting
// differs; the database itself remains the judge of syntax.
package sqlcheck

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TokenKind classifies a token.
type TokenKind int

// Token kinds.
const (
	Word    TokenKind = iota // keyword or bare identifier
	Quoted                   // "ident", `ident` or [ident]
	String                   // 'text' or $tag$text$tag$
	Number                   // 12, 1.5e3
	Punct                    // any other single character
	Comment                  // -- line or /* block */
	Space                    // whitespace
)

// Token is one lexical unit with its byte offset in the source.
type Token struct {
	Kind TokenKind
	Text string
	Pos  int
}

// Options selects the quoting rules of an engine.
type Options struct {
	// DollarQuotes enables PostgreSQL $tag$…$tag$ strings, E'…' backslash
	// escapes and nested block comments.
	DollarQuotes bool
	// Backticks enables `ident` (MySQL, MariaDB) and backslash escapes in
	// strings.
	Backticks bool
	// Brackets enables [ident] (SQL Server).
	Brackets bool
}

// ErrExecutableComment reports a MySQL /*! ... */ comment: the server runs
// its content, so it cannot be treated as a comment.
var ErrExecutableComment = errors.New("executable comments (/*! ... */) are not supported")

// ErrUnterminated reports a string, identifier or comment without its end.
var ErrUnterminated = errors.New("unterminated string, identifier or comment")

// Tokenize splits src into tokens. Every byte of src ends up in exactly one
// token, so concatenating the token texts restores the input.
func Tokenize(src string, opts Options) ([]Token, error) {
	var tokens []Token
	pos := 0
	emit := func(kind TokenKind, end int) {
		tokens = append(tokens, Token{Kind: kind, Text: src[pos:end], Pos: pos})
		pos = end
	}
	for pos < len(src) {
		ch, size := utf8.DecodeRuneInString(src[pos:])
		rest := src[pos:]
		switch {
		case unicode.IsSpace(ch):
			end := pos + size
			for end < len(src) {
				next, n := utf8.DecodeRuneInString(src[end:])
				if !unicode.IsSpace(next) {
					break
				}
				end += n
			}
			emit(Space, end)
		case ch == '#' && opts.Backticks:
			end := strings.IndexByte(rest, '\n')
			if end < 0 {
				end = len(rest)
			}
			emit(Comment, pos+end)
		case opts.Backticks && (strings.HasPrefix(rest, "/*!") || strings.HasPrefix(rest, "/*M!")):
			return nil, fmt.Errorf("%w at offset %d", ErrExecutableComment, pos)
		case strings.HasPrefix(rest, "--"):
			end := strings.IndexByte(rest, '\n')
			if end < 0 {
				end = len(rest)
			}
			emit(Comment, pos+end)
		case strings.HasPrefix(rest, "/*"):
			end, ok := blockCommentEnd(rest, opts.DollarQuotes)
			if !ok {
				return nil, fmt.Errorf("%w at offset %d", ErrUnterminated, pos)
			}
			emit(Comment, pos+end)
		case ch == '\'':
			backslash := opts.Backticks || (opts.DollarQuotes && prevIsE(tokens))
			end, ok := quoteEnd(rest, '\'', backslash)
			if !ok {
				return nil, fmt.Errorf("%w at offset %d", ErrUnterminated, pos)
			}
			emit(String, pos+end)
		case ch == '"' || (ch == '`' && opts.Backticks):
			end, ok := quoteEnd(rest, byte(ch), false)
			if !ok {
				return nil, fmt.Errorf("%w at offset %d", ErrUnterminated, pos)
			}
			emit(Quoted, pos+end)
		case ch == '[' && opts.Brackets:
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				return nil, fmt.Errorf("%w at offset %d", ErrUnterminated, pos)
			}
			emit(Quoted, pos+end+1)
		case ch == '$' && opts.DollarQuotes && dollarTag(rest) != "":
			tag := dollarTag(rest)
			end := strings.Index(rest[len(tag):], tag)
			if end < 0 {
				return nil, fmt.Errorf("%w at offset %d", ErrUnterminated, pos)
			}
			emit(String, pos+len(tag)+end+len(tag))
		case isWordStart(ch):
			end := pos + size
			for end < len(src) {
				next, n := utf8.DecodeRuneInString(src[end:])
				if !isWordPart(next) {
					break
				}
				end += n
			}
			emit(Word, end)
		case ch >= '0' && ch <= '9':
			end := pos + size
			for end < len(src) && (isDigit(src[end]) || src[end] == '.' || ((src[end] == 'e' || src[end] == 'E') && end+1 < len(src))) {
				end++
			}
			emit(Number, end)
		default:
			emit(Punct, pos+size)
		}
	}
	return tokens, nil
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isWordStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }

func isWordPart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// prevIsE reports whether the previous token is a lone E, as in E'a\'b'.
func prevIsE(tokens []Token) bool {
	if len(tokens) == 0 {
		return false
	}
	last := tokens[len(tokens)-1]
	return last.Kind == Word && (last.Text == "E" || last.Text == "e")
}

// quoteEnd returns the length of the quoted run starting at s[0]; a doubled
// quote is an escaped quote, and so is a backslash pair when allowed.
func quoteEnd(s string, quote byte, backslash bool) (int, bool) {
	for i := 1; i < len(s); i++ {
		switch {
		case backslash && s[i] == '\\':
			i++
		case s[i] == quote:
			if i+1 < len(s) && s[i+1] == quote {
				i++
				continue
			}
			return i + 1, true
		}
	}
	return 0, false
}

// blockCommentEnd returns the length of the comment starting at s[0]. With
// nest, /* */ pairs nest as in PostgreSQL.
func blockCommentEnd(s string, nest bool) (int, bool) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch {
		case strings.HasPrefix(s[i:], "/*"):
			depth++
			i++
			if !nest && depth > 1 {
				depth = 1
			}
		case strings.HasPrefix(s[i:], "*/"):
			depth--
			i++
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

// dollarTag returns "$tag$" when s starts with a dollar-quote opener, else "".
func dollarTag(s string) string {
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '$':
			return s[:i+1]
		case s[i] == '_' || isDigit(s[i]) && i > 1 || s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z':
		default:
			return ""
		}
	}
	return ""
}
