// Package safeurl parses URLs that may carry a password without leaking it:
// net/url puts the whole URL into its parse errors, and those end up in
// logs and flash messages.
package safeurl

import (
	"errors"
	"net/url"
)

// Parse is url.Parse with an error that names only what is wrong.
func Parse(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return nil, urlErr.Err
		}
		return nil, errors.New("invalid URL")
	}
	return u, nil
}
