package query

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// maxShellDepth bounds nesting so hostile input cannot exhaust the stack.
const maxShellDepth = 100

// SyntaxError is a parse failure with its position in the input.
type SyntaxError struct {
	Line, Column int
	Message      string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("line %d, column %d: %s", e.Line, e.Column, e.Message)
}

// ParseShell parses one mongo-shell style value: documents with unquoted or
// quoted keys, arrays, strings in either quote style, numbers, regex literals
// (/re/i) and the usual constructors (ObjectId, ISODate, NumberLong, UUID, ...).
// It is a plain recursive-descent parser. Nothing is evaluated, so input can
// never execute code.
//
// Integers become Int32 when they fit, otherwise Int64; other numbers are
// Double. Extended JSON wrappers such as {"$oid": "..."} are accepted too.
func ParseShell(input string) (any, error) {
	p := &shellParser{input: input}
	value, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.pos < len(p.input) {
		return nil, p.errorf("unexpected %q after the value", p.peekRune())
	}
	return value, nil
}

// ParseShellDocument parses input that must be a single document.
func ParseShellDocument(input string) (bson.D, error) {
	value, err := ParseShell(input)
	if err != nil {
		return nil, err
	}
	document, ok := value.(bson.D)
	if !ok {
		return nil, errors.New("must be a document enclosed in braces")
	}
	return document, nil
}

// ParseShellArray parses input that must be a single array, e.g. a pipeline.
func ParseShellArray(input string) (bson.A, error) {
	value, err := ParseShell(input)
	if err != nil {
		return nil, err
	}
	array, ok := value.(bson.A)
	if !ok {
		return nil, errors.New("must be an array enclosed in brackets")
	}
	return array, nil
}

type shellParser struct {
	input string
	pos   int
	depth int
}

func (p *shellParser) errorf(format string, args ...any) error {
	line, column := 1, 1
	for _, r := range p.input[:min(p.pos, len(p.input))] {
		if r == '\n' {
			line++
			column = 1
		} else {
			column++
		}
	}
	return &SyntaxError{Line: line, Column: column, Message: fmt.Sprintf(format, args...)}
}

func (p *shellParser) peekRune() rune {
	r, _ := utf8.DecodeRuneInString(p.input[p.pos:])
	return r
}

// skipSpace skips whitespace and // and /* */ comments.
func (p *shellParser) skipSpace() {
	for p.pos < len(p.input) {
		switch c := p.input[p.pos]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			p.pos++
		case strings.HasPrefix(p.input[p.pos:], "//"):
			end := strings.IndexByte(p.input[p.pos:], '\n')
			if end < 0 {
				p.pos = len(p.input)
			} else {
				p.pos += end + 1
			}
		case strings.HasPrefix(p.input[p.pos:], "/*"):
			end := strings.Index(p.input[p.pos+2:], "*/")
			if end < 0 {
				p.pos = len(p.input)
			} else {
				p.pos += end + 4
			}
		default:
			return
		}
	}
}

func (p *shellParser) consume(c byte) bool {
	p.skipSpace()
	if p.pos < len(p.input) && p.input[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func (p *shellParser) parseValue() (any, error) {
	p.skipSpace()
	if p.pos >= len(p.input) {
		return nil, p.errorf("unexpected end of input")
	}
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxShellDepth {
		return nil, p.errorf("nesting deeper than %d levels", maxShellDepth)
	}

	switch c := p.input[p.pos]; {
	case c == '{':
		return p.parseObject()
	case c == '[':
		return p.parseArray()
	case c == '"' || c == '\'':
		return p.parseString()
	case c == '/':
		return p.parseRegex()
	case c == '-' || c == '+' || c == '.' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	case isIdentStart(c):
		return p.parseIdentifier()
	default:
		return nil, p.errorf("unexpected %q", p.peekRune())
	}
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool { return isIdentStart(c) || (c >= '0' && c <= '9') }

func (p *shellParser) parseObject() (any, error) {
	p.pos++ // {
	document := bson.D{}
	for {
		p.skipSpace()
		if p.consume('}') {
			break
		}
		key, err := p.parseKey()
		if err != nil {
			return nil, err
		}
		if !p.consume(':') {
			return nil, p.errorf("expected ':' after key %q", key)
		}
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		document = append(document, bson.E{Key: key, Value: value})
		if p.consume(',') {
			continue
		}
		if p.consume('}') {
			break
		}
		return nil, p.errorf("expected ',' or '}'")
	}
	return p.extendedJSON(document)
}

func (p *shellParser) parseKey() (string, error) {
	p.skipSpace()
	if p.pos >= len(p.input) {
		return "", p.errorf("unexpected end of input, expected a key")
	}
	c := p.input[p.pos]
	if c == '"' || c == '\'' {
		value, err := p.parseString()
		if err != nil {
			return "", err
		}
		return value.(string), nil
	}
	if !isIdentStart(c) {
		return "", p.errorf("expected a key, found %q", p.peekRune())
	}
	start := p.pos
	for p.pos < len(p.input) && isIdentPart(p.input[p.pos]) {
		p.pos++
	}
	return p.input[start:p.pos], nil
}

func (p *shellParser) parseArray() (any, error) {
	p.pos++ // [
	array := bson.A{}
	for {
		p.skipSpace()
		if p.consume(']') {
			return array, nil
		}
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		array = append(array, value)
		if p.consume(',') {
			continue
		}
		if p.consume(']') {
			return array, nil
		}
		return nil, p.errorf("expected ',' or ']'")
	}
}

func (p *shellParser) parseString() (any, error) {
	quote := p.input[p.pos]
	p.pos++
	var out strings.Builder
	for p.pos < len(p.input) {
		c := p.input[p.pos]
		switch c {
		case quote:
			p.pos++
			return out.String(), nil
		case '\n':
			return nil, p.errorf("unterminated string")
		case '\\':
			p.pos++
			if err := p.parseEscape(&out); err != nil {
				return nil, err
			}
		default:
			r, size := utf8.DecodeRuneInString(p.input[p.pos:])
			out.WriteRune(r)
			p.pos += size
		}
	}
	return nil, p.errorf("unterminated string")
}

func (p *shellParser) parseEscape(out *strings.Builder) error {
	if p.pos >= len(p.input) {
		return p.errorf("unterminated string")
	}
	c := p.input[p.pos]
	p.pos++
	switch c {
	case 'n':
		out.WriteByte('\n')
	case 't':
		out.WriteByte('\t')
	case 'r':
		out.WriteByte('\r')
	case 'b':
		out.WriteByte('\b')
	case 'f':
		out.WriteByte('\f')
	case 'v':
		out.WriteByte('\v')
	case '0':
		out.WriteByte(0)
	case '\\', '"', '\'', '/':
		out.WriteByte(c)
	case 'x':
		value, err := p.hexDigits(2)
		if err != nil {
			return err
		}
		out.WriteRune(rune(value))
	case 'u':
		value, err := p.hexDigits(4)
		if err != nil {
			return err
		}
		r := rune(value)
		if utf16.IsSurrogate(r) && strings.HasPrefix(p.input[p.pos:], `\u`) {
			save := p.pos
			p.pos += 2
			if low, err := p.hexDigits(4); err == nil {
				if combined := utf16.DecodeRune(r, rune(low)); combined != utf8.RuneError {
					out.WriteRune(combined)
					return nil
				}
			}
			p.pos = save
		}
		out.WriteRune(r)
	default:
		return p.errorf("unknown escape \\%c", c)
	}
	return nil
}

func (p *shellParser) hexDigits(count int) (int, error) {
	if p.pos+count > len(p.input) {
		return 0, p.errorf("incomplete escape")
	}
	value, err := strconv.ParseUint(p.input[p.pos:p.pos+count], 16, 32)
	if err != nil {
		return 0, p.errorf("invalid hex escape")
	}
	p.pos += count
	return int(value), nil
}

func (p *shellParser) parseRegex() (any, error) {
	p.pos++ // opening /
	start := p.pos
	inClass := false
	for p.pos < len(p.input) {
		switch c := p.input[p.pos]; {
		case c == '\n':
			return nil, p.errorf("unterminated regular expression")
		case c == '\\':
			p.pos++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			pattern := p.input[start:p.pos]
			p.pos++
			flagStart := p.pos
			for p.pos < len(p.input) && isIdentPart(p.input[p.pos]) {
				p.pos++
			}
			return bson.Regex{Pattern: pattern, Options: regexOptions(p.input[flagStart:p.pos])}, nil
		}
		p.pos++
	}
	return nil, p.errorf("unterminated regular expression")
}

// regexOptions keeps the flags MongoDB understands, sorted as the server
// expects, and drops JavaScript-only ones (g, u, y).
func regexOptions(flags string) string {
	var out strings.Builder
	for _, flag := range "imsx" {
		if strings.ContainsRune(flags, flag) {
			out.WriteRune(flag)
		}
	}
	return out.String()
}

func (p *shellParser) parseNumber() (any, error) {
	start := p.pos
	if c := p.input[p.pos]; c == '-' || c == '+' {
		p.pos++
	}
	rest := p.input[p.pos:]
	switch {
	case strings.HasPrefix(rest, "Infinity"):
		p.pos += len("Infinity")
		if p.input[start] == '-' {
			return math.Inf(-1), nil
		}
		return math.Inf(1), nil
	case strings.HasPrefix(rest, "NaN"):
		p.pos += len("NaN")
		return math.NaN(), nil
	case strings.HasPrefix(rest, "0x") || strings.HasPrefix(rest, "0X"):
		p.pos += 2
		digitsStart := p.pos
		for p.pos < len(p.input) && strings.IndexByte("0123456789abcdefABCDEF", p.input[p.pos]) >= 0 {
			p.pos++
		}
		value, err := strconv.ParseInt(p.input[digitsStart:p.pos], 16, 64)
		if err != nil {
			return nil, p.errorf("invalid hexadecimal number")
		}
		if p.input[start] == '-' {
			value = -value
		}
		return integer(value), nil
	}
	isInteger := true
	for p.pos < len(p.input) {
		c := p.input[p.pos]
		switch {
		case c >= '0' && c <= '9':
		case c == '.':
			isInteger = false
		case c == 'e' || c == 'E':
			isInteger = false
			if p.pos+1 < len(p.input) && (p.input[p.pos+1] == '+' || p.input[p.pos+1] == '-') {
				p.pos++
			}
		default:
			goto done
		}
		p.pos++
	}
done:
	text := strings.TrimPrefix(p.input[start:p.pos], "+")
	if isInteger {
		if value, err := strconv.ParseInt(text, 10, 64); err == nil {
			return integer(value), nil
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		p.pos = start
		return nil, p.errorf("invalid number %q", text)
	}
	return value, nil
}

func integer(value int64) any {
	if value >= math.MinInt32 && value <= math.MaxInt32 {
		return int32(value)
	}
	return value
}

func (p *shellParser) parseIdentifier() (any, error) {
	start := p.pos
	for p.pos < len(p.input) && isIdentPart(p.input[p.pos]) {
		p.pos++
	}
	name := p.input[start:p.pos]
	if name == "new" {
		p.skipSpace()
		if p.pos >= len(p.input) || !isIdentStart(p.input[p.pos]) {
			return nil, p.errorf("expected a constructor after 'new'")
		}
		return p.parseIdentifier()
	}
	switch name {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null", "undefined":
		return nil, nil
	case "Infinity":
		return math.Inf(1), nil
	case "NaN":
		return math.NaN(), nil
	case "MinKey", "MaxKey":
		p.optionalEmptyCall()
		if name == "MinKey" {
			return bson.MinKey{}, nil
		}
		return bson.MaxKey{}, nil
	}

	p.skipSpace()
	if p.pos >= len(p.input) || p.input[p.pos] != '(' {
		p.pos = start
		return nil, p.errorf("unknown identifier %q (quote strings; supported constructors need parentheses)", name)
	}
	p.pos++
	args, err := p.parseArguments()
	if err != nil {
		return nil, err
	}
	value, err := construct(name, args)
	if err != nil {
		p.pos = start
		return nil, p.errorf("%s", err.Error())
	}
	return value, nil
}

func (p *shellParser) optionalEmptyCall() {
	save := p.pos
	if p.consume('(') && p.consume(')') {
		return
	}
	p.pos = save
}

func (p *shellParser) parseArguments() ([]any, error) {
	var args []any
	for {
		p.skipSpace()
		if p.consume(')') {
			return args, nil
		}
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		args = append(args, value)
		if p.consume(',') {
			continue
		}
		if p.consume(')') {
			return args, nil
		}
		return nil, p.errorf("expected ',' or ')'")
	}
}

// construct builds the value for a shell constructor call.
func construct(name string, args []any) (any, error) {
	switch name {
	case "ObjectId":
		if len(args) == 0 {
			return bson.NewObjectID(), nil
		}
		text, ok := args[0].(string)
		if !ok || len(args) != 1 {
			return nil, errors.New("ObjectId expects exactly one hex string")
		}
		id, err := bson.ObjectIDFromHex(text)
		if err != nil {
			return nil, errors.New("ObjectId expects exactly 24 hexadecimal characters")
		}
		return id, nil
	case "ISODate", "Date":
		return constructDate(name, args)
	case "NumberLong", "Long":
		return constructInteger(name, args, math.MinInt64, math.MaxInt64, func(v int64) any { return v })
	case "NumberInt", "Int32":
		return constructInteger(name, args, math.MinInt32, math.MaxInt32, func(v int64) any { return int32(v) })
	case "NumberDecimal", "Decimal128":
		if len(args) != 1 {
			return nil, fmt.Errorf("%s expects one argument", name)
		}
		text, ok := args[0].(string)
		if !ok {
			text = numberText(args[0])
		}
		decimal, err := bson.ParseDecimal128(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		return decimal, nil
	case "Double", "NumberDouble":
		if len(args) != 1 {
			return nil, fmt.Errorf("%s expects one argument", name)
		}
		switch v := args[0].(type) {
		case int32:
			return float64(v), nil
		case int64:
			return float64(v), nil
		case float64:
			return v, nil
		case string:
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: invalid number %q", name, v)
			}
			return f, nil
		}
		return nil, fmt.Errorf("%s expects a number", name)
	case "UUID":
		if len(args) != 1 {
			return nil, errors.New("UUID expects one string")
		}
		text, ok := args[0].(string)
		if !ok {
			return nil, errors.New("UUID expects one string")
		}
		return ParseUUID(text)
	case "BinData":
		if len(args) != 2 {
			return nil, errors.New("BinData expects a subtype and a base64 string")
		}
		subtype, ok := toInt64(args[0])
		text, isString := args[1].(string)
		if !ok || !isString || subtype < 0 || subtype > 255 {
			return nil, errors.New("BinData expects a subtype (0-255) and a base64 string")
		}
		data, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Errorf("BinData: invalid base64: %v", err)
		}
		return bson.Binary{Subtype: byte(subtype), Data: data}, nil
	case "Timestamp":
		if len(args) != 2 {
			return nil, fmt.Errorf("%s expects seconds and increment", name)
		}
		seconds, ok1 := toInt64(args[0])
		increment, ok2 := toInt64(args[1])
		if !ok1 || !ok2 || seconds < 0 || increment < 0 || seconds > math.MaxUint32 || increment > math.MaxUint32 {
			return nil, fmt.Errorf("%s expects two unsigned 32-bit integers", name)
		}
		return bson.Timestamp{T: uint32(seconds), I: uint32(increment)}, nil
	case "RegExp":
		if len(args) < 1 || len(args) > 2 {
			return nil, errors.New("RegExp expects a pattern and optional flags")
		}
		pattern, ok := args[0].(string)
		if !ok {
			return nil, errors.New("RegExp expects a string pattern")
		}
		flags := ""
		if len(args) == 2 {
			if flags, ok = args[1].(string); !ok {
				return nil, errors.New("RegExp flags must be a string")
			}
		}
		return bson.Regex{Pattern: pattern, Options: regexOptions(flags)}, nil
	}
	return nil, fmt.Errorf("unknown constructor %q", name)
}

func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int32:
		return int64(v), true
	case int64:
		return v, true
	}
	return 0, false
}

func numberText(value any) string {
	switch v := value.(type) {
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	return ""
}

func constructInteger(name string, args []any, low, high int64, wrap func(int64) any) (any, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("%s expects one argument", name)
	}
	var value int64
	switch v := args[0].(type) {
	case int32:
		value = int64(v)
	case int64:
		value = v
	case float64:
		if v != math.Trunc(v) || v < float64(low) || v > float64(high) {
			return nil, fmt.Errorf("%s: %v is not a whole number in range", name, v)
		}
		value = int64(v)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || parsed < low || parsed > high {
			return nil, fmt.Errorf("%s: %q is not an integer in range", name, v)
		}
		value = parsed
	default:
		return nil, fmt.Errorf("%s expects a number or numeric string", name)
	}
	if value < low || value > high {
		return nil, fmt.Errorf("%s: %d is out of range", name, value)
	}
	return wrap(value), nil
}

// ParseUUID converts the textual form (hyphens optional) into a BSON binary of
// UUID subtype 4.
func ParseUUID(text string) (bson.Binary, error) {
	hex := strings.ReplaceAll(text, "-", "")
	if len(hex) != 32 {
		return bson.Binary{}, fmt.Errorf("UUID: %q is not a UUID", text)
	}
	data := make([]byte, 16)
	for i := range data {
		value, err := strconv.ParseUint(hex[2*i:2*i+2], 16, 8)
		if err != nil {
			return bson.Binary{}, fmt.Errorf("UUID: %q is not a UUID", text)
		}
		data[i] = byte(value)
	}
	return bson.Binary{Subtype: bson.TypeBinaryUUID, Data: data}, nil
}

var dateLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

func constructDate(name string, args []any) (any, error) {
	if len(args) == 0 {
		return bson.NewDateTimeFromTime(time.Now()), nil
	}
	if len(args) != 1 {
		return nil, fmt.Errorf("%s expects at most one argument", name)
	}
	switch v := args[0].(type) {
	case string:
		for _, layout := range dateLayouts {
			if parsed, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
				return bson.NewDateTimeFromTime(parsed), nil
			}
		}
		return nil, fmt.Errorf("%s: cannot parse date %q (use RFC3339, e.g. 2025-01-01T00:00:00Z)", name, v)
	case int32:
		return bson.DateTime(v), nil
	case int64:
		return bson.DateTime(v), nil
	case float64:
		return bson.DateTime(int64(v)), nil
	}
	return nil, fmt.Errorf("%s expects a date string or milliseconds", name)
}

// extendedJSONKeys are the single-key wrappers Extended JSON uses for types.
var extendedJSONKeys = map[string]bool{
	"$oid": true, "$date": true, "$numberLong": true, "$numberInt": true,
	"$numberDecimal": true, "$numberDouble": true, "$regularExpression": true,
	"$uuid": true, "$binary": true, "$timestamp": true, "$minKey": true, "$maxKey": true,
}

// extendedJSON turns {"$oid": "..."}-style wrappers into typed values so
// pasted Extended JSON keeps working next to shell syntax.
func (p *shellParser) extendedJSON(document bson.D) (any, error) {
	if len(document) != 1 || !extendedJSONKeys[document[0].Key] {
		return document, nil
	}
	text, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: document}}, false, false)
	if err != nil {
		return nil, p.errorf("invalid Extended JSON value %s", document[0].Key)
	}
	var wrapped bson.D
	if err := bson.UnmarshalExtJSON(text, false, &wrapped); err != nil || len(wrapped) != 1 {
		return nil, p.errorf("invalid Extended JSON value %s", document[0].Key)
	}
	return wrapped[0].Value, nil
}
