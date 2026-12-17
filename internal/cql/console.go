package cql

import (
	"context"
	"fmt"
	"strings"
)

// Policy limits what the console may do.
type Policy struct{ ReadOnly, NoDelete bool }

// keyword returns the first word of a statement, skipping whitespace and
// comments (--, // and /* */). The server runs one statement per request, so
// the first word decides what kind of statement it is.
func keyword(text string) (word, rest string) {
	for {
		text = strings.TrimLeft(text, " \t\r\n")
		switch {
		case strings.HasPrefix(text, "--"), strings.HasPrefix(text, "//"):
			if i := strings.IndexByte(text, '\n'); i >= 0 {
				text = text[i+1:]
				continue
			}
			return "", ""
		case strings.HasPrefix(text, "/*"):
			if i := strings.Index(text, "*/"); i >= 0 {
				text = text[i+2:]
				continue
			}
			return "", ""
		}
		break
	}
	end := strings.IndexAny(text, " \t\r\n(;")
	if end < 0 {
		end = len(text)
	}
	return strings.ToUpper(text[:end]), text[end:]
}

// Check applies the policy to a statement.
func (p Policy) Check(text string) error {
	word, rest := keyword(text)
	second, _ := keyword(rest)
	switch word {
	case "":
		return fmt.Errorf("%w: empty statement", ErrBadInput)
	case "USE":
		return fmt.Errorf("%w: USE would change the keyspace of the shared session; name the keyspace in the statement", ErrForbidden)
	case "GRANT", "REVOKE", "LOGIN":
		return fmt.Errorf("%w: %s is not available in this console", ErrForbidden, word)
	case "CREATE", "ALTER", "DROP":
		if second == "ROLE" || second == "USER" {
			return fmt.Errorf("%w: roles and users are not managed here", ErrForbidden)
		}
	}
	reads := word == "SELECT" || word == "LIST"
	if p.ReadOnly && !reads {
		return fmt.Errorf("%w: %s changes data, but this connection is read-only", ErrForbidden, word)
	}
	if p.NoDelete {
		upper := strings.ToUpper(text)
		if word == "DELETE" || word == "DROP" || word == "TRUNCATE" || (word == "BEGIN" && strings.Contains(upper, "DELETE")) {
			return fmt.Errorf("%w: %s removes data, which is disabled", ErrForbidden, word)
		}
	}
	return nil
}

// Exec runs one statement after the policy check. A SELECT returns its first
// page; the rest returns no rows.
func (c *Client) Exec(ctx context.Context, text string, policy Policy) (Page, error) {
	text = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(text), ";"))
	if err := policy.Check(text); err != nil {
		return Page{}, err
	}
	iter := c.session.Query(text).WithContext(ctx).PageSize(PageRows).Iter()
	var page Page
	if err := readRows(iter, &page, PageRows); err != nil {
		_ = iter.Close()
		return page, fmt.Errorf("%w: %s", ErrStatement, err.Error())
	}
	if next := iter.PageState(); len(next) > 0 {
		page.Next = "more rows exist; add a LIMIT or narrow the WHERE clause"
	}
	if err := iter.Close(); err != nil {
		return page, fmt.Errorf("%w: %s", ErrStatement, err.Error())
	}
	return page, nil
}
