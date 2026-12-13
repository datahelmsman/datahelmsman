// Package store keeps the application's own data (users, and later saved
// connections) in an embedded bbolt database. bbolt is pure Go, so the binary
// stays free of cgo. Values are JSON; every change runs in one transaction.
package store
