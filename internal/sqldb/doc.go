// Package sqldb talks to table-oriented databases through database/sql. It is
// the only package that imports SQL drivers; everything engine specific lives
// behind the Dialect interface.
package sqldb
