package sqldb

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// ErrBadSpec reports a table definition that is refused; the message is for
// the user.
var ErrBadSpec = errors.New("invalid table definition")

// ErrUnsupported reports an operation the engine or connection kind lacks.
var ErrUnsupported = errors.New("not supported for this kind of connection")

// ColumnSpec describes one column of a new table.
type ColumnSpec struct {
	Name string
	// Type is a base type with optional (length) or (precision, scale) and,
	// for PostgreSQL, a trailing [] — never free-form SQL.
	Type    string
	NotNull bool
	PK      bool
	// AutoIncrement makes an integer column generate its own values.
	AutoIncrement bool
	// Default is empty, a number, one of the dialect's default expressions,
	// or text that becomes a quoted string literal.
	Default string
}

// TableSpec describes a table to create.
type TableSpec struct {
	Schema  string
	Name    string
	Columns []ColumnSpec
}

const maxIdentifier = 63

// ValidName checks a schema, table, column or database name. Names are always
// quoted, so almost anything is safe; this rules out what only causes
// confusion: empty or long names and control characters.
func ValidName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return fmt.Errorf("%w: a name is empty", ErrBadSpec)
	case len(name) > maxIdentifier:
		return fmt.Errorf("%w: %q is longer than %d bytes", ErrBadSpec, name, maxIdentifier)
	case name != strings.TrimSpace(name):
		return fmt.Errorf("%w: %q has leading or trailing spaces", ErrBadSpec, name)
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == 0xFFFD {
			return fmt.Errorf("%w: %q contains a control or invalid character", ErrBadSpec, name)
		}
	}
	return nil
}

var typeShape = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9 ]*?)\s*(\(\s*(\d{1,5}|[Mm][Aa][Xx])\s*(,\s*\d{1,5}\s*)?\))?\s*(\[\])?$`)

// CheckType validates a column type against the dialect's list and returns
// its normalised text.
func CheckType(dialect Dialect, text string) (string, error) {
	match := typeShape.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return "", fmt.Errorf("%w: type %q is not valid", ErrBadSpec, text)
	}
	base := strings.Join(strings.Fields(strings.ToLower(match[1])), " ")
	if aliases, ok := dialect.(interface{ typeAliases() map[string]string }); ok {
		if canonical, ok := aliases.typeAliases()[base]; ok {
			base = canonical
		}
	}
	found := false
	for _, allowed := range dialect.ColumnTypes() {
		if base == allowed {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("%w: type %q is not offered for this database", ErrBadSpec, base)
	}
	if match[5] != "" && dialect.Kind() != "postgres" {
		return "", fmt.Errorf("%w: array types are only available in PostgreSQL", ErrBadSpec)
	}
	return base + strings.ToLower(strings.ReplaceAll(match[2], " ", "")) + match[5], nil
}

var numberLiteral = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

// defaultSQL turns the form's default text into a safe SQL expression.
func defaultSQL(dialect Dialect, text string) (string, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return "", nil
	case numberLiteral.MatchString(text):
		return text, nil
	}
	for _, allowed := range dialect.DefaultExpressions() {
		if strings.EqualFold(text, allowed) {
			return allowed, nil
		}
	}
	if strings.ContainsRune(text, 0) {
		return "", fmt.Errorf("%w: default contains a NUL character", ErrBadSpec)
	}
	prefix := ""
	if p, ok := dialect.(interface{ stringLiteralPrefix() string }); ok {
		prefix = p.stringLiteralPrefix()
	}
	return prefix + "'" + strings.ReplaceAll(text, "'", "''") + "'", nil
}

// BuildCreateTable renders the CREATE TABLE statement for spec without
// running it.
func (d *DB) BuildCreateTable(spec TableSpec) (string, error) {
	return buildCreateTable(d.dialect, spec)
}

func buildCreateTable(dialect Dialect, spec TableSpec) (string, error) {
	if err := ValidName(spec.Name); err != nil {
		return "", err
	}
	if spec.Schema != "" {
		if err := ValidName(spec.Schema); err != nil {
			return "", err
		}
	}
	if len(spec.Columns) == 0 {
		return "", fmt.Errorf("%w: a table needs at least one column", ErrBadSpec)
	}
	var key []string
	seen := map[string]bool{}
	for _, column := range spec.Columns {
		if err := ValidName(column.Name); err != nil {
			return "", err
		}
		if seen[column.Name] {
			return "", fmt.Errorf("%w: column %q appears twice", ErrBadSpec, column.Name)
		}
		seen[column.Name] = true
		if column.PK {
			key = append(key, dialect.QuoteIdent(column.Name))
		}
	}
	lines := make([]string, 0, len(spec.Columns)+1)
	inlineKey := false
	for _, column := range spec.Columns {
		kind, err := CheckType(dialect, column.Type)
		if err != nil {
			return "", fmt.Errorf("column %q: %w", column.Name, err)
		}
		column.Type = kind
		if column.Default, err = defaultSQL(dialect, column.Default); err != nil {
			return "", err
		}
		line, inline, err := dialect.ColumnDDL(column, len(key) == 1)
		if err != nil {
			return "", fmt.Errorf("column %q: %w", column.Name, err)
		}
		inlineKey = inlineKey || inline
		lines = append(lines, "    "+line)
	}
	if len(key) > 0 && !inlineKey {
		lines = append(lines, "    PRIMARY KEY ("+strings.Join(key, ", ")+")")
	}
	target := dialect.QuoteIdent(spec.Name)
	if spec.Schema != "" {
		target = dialect.QuoteTable(spec.Schema, spec.Name)
	}
	suffix := ""
	if s, ok := dialect.(interface{ createSuffix(TableSpec) string }); ok {
		suffix = s.createSuffix(spec)
	}
	return "CREATE TABLE " + target + " (\n" + strings.Join(lines, ",\n") + "\n)" + suffix, nil
}

// ColumnTypes returns the types the editor offers.
func (d *DB) ColumnTypes() []string { return d.dialect.ColumnTypes() }

// CreateTable creates a table and returns the statement that ran.
func (d *DB) CreateTable(ctx context.Context, spec TableSpec) (string, error) {
	if d.denyWrites {
		return "", ErrReadOnly
	}
	if schemas, err := d.dialect.Schemas(ctx, d.sql); err != nil {
		return "", err
	} else if !contains(schemas, spec.Schema) {
		return "", fmt.Errorf("%w: schema %q", ErrNotFound, spec.Schema)
	}
	statement, err := buildCreateTable(d.dialect, spec)
	if err != nil {
		return "", err
	}
	if _, err := d.exec(ctx, d.sql, statement); err != nil {
		return statement, err
	}
	return statement, nil
}

// DropTable removes a table or view.
func (d *DB) DropTable(ctx context.Context, schema, table string) error {
	if d.denyWrites {
		return ErrReadOnly
	}
	info, err := d.info(ctx, schema, table, false)
	if err != nil {
		return err
	}
	kind := "TABLE"
	switch info.Table.Kind {
	case "view":
		kind = "VIEW"
	case "matview":
		kind = "MATERIALIZED VIEW"
	case "foreign":
		kind = "FOREIGN TABLE"
	default:
		if info.Table.View {
			kind = "VIEW"
		}
	}
	_, err = d.exec(ctx, d.sql, "DROP "+kind+" "+d.dialect.QuoteTable(schema, table))
	return err
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
