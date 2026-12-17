package cb

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Policy limits what the console runs.
type Policy struct{ ReadOnly, NoDelete bool }

// words returns the upper-case words of a statement outside string literals,
// quoted identifiers and comments.
func words(text string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.ToUpper(cur.String()))
			cur.Reset()
		}
	}
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case ch == '\'' || ch == '"' || ch == '`':
			flush()
			for i++; i < len(text) && text[i] != ch; i++ {
				if text[i] == '\\' {
					i++
				}
			}
		case ch == '-' && i+1 < len(text) && text[i+1] == '-':
			flush()
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case ch == '/' && i+1 < len(text) && text[i+1] == '*':
			flush()
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return out
			}
			i += end + 3
		case ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9':
			cur.WriteByte(ch)
		default:
			flush()
		}
	}
	flush()
	return out
}

// Check applies the policy. Read-only connections additionally ask the
// server for read-only mode, which refuses everything that writes.
func (p Policy) Check(text string) error {
	w := words(text)
	if len(w) == 0 {
		return fmt.Errorf("%w: empty statement", ErrBadInput)
	}
	for _, word := range w {
		if word == "GRANT" || word == "REVOKE" {
			return fmt.Errorf("%w: %s is not available in this console", ErrForbidden, word)
		}
	}
	if p.NoDelete {
		for _, word := range w {
			switch word {
			case "DELETE", "DROP", "MERGE":
				return fmt.Errorf("%w: %s removes data, which is disabled", ErrForbidden, word)
			}
		}
	}
	return nil
}

// Exec runs a console statement.
func (c *Client) Exec(ctx context.Context, text string, policy Policy) (Page, error) {
	text = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(text), ";"))
	if err := policy.Check(text); err != nil {
		return Page{}, err
	}
	rows, err := c.query(ctx, text, nil, policy.ReadOnly)
	if err != nil {
		return Page{}, err
	}
	return tabulate(rows), nil
}

// tabulate shows rows that are objects as columns and anything else as one
// column of JSON.
func tabulate(rows []json.RawMessage) Page {
	var page Page
	if len(rows) > PageRows {
		rows = rows[:PageRows]
		page.Next = "more rows exist; add a LIMIT"
	}
	objects := make([]map[string]json.RawMessage, 0, len(rows))
	columns := map[string]bool{}
	for _, raw := range rows {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj == nil {
			objects = nil
			break
		}
		for k := range obj {
			columns[k] = true
		}
		objects = append(objects, obj)
	}
	if objects == nil {
		if len(rows) == 0 {
			return page
		}
		page.Columns = []string{"result"}
		for _, raw := range rows {
			page.Rows = append(page.Rows, []string{cut(string(raw))})
		}
		return page
	}
	for k := range columns {
		page.Columns = append(page.Columns, k)
	}
	sort.Strings(page.Columns)
	for _, obj := range objects {
		row := make([]string, len(page.Columns))
		for i, k := range page.Columns {
			if v, ok := obj[k]; ok {
				row[i] = cut(string(v))
			}
		}
		page.Rows = append(page.Rows, row)
	}
	return page
}
