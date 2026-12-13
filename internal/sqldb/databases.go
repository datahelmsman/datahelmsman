package sqldb

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// DatabaseInfo is one database of a server.
type DatabaseInfo struct {
	Name  string
	Owner string
	// Size is in bytes, -1 when unknown.
	Size int64
	// Current marks the database this connection is attached to.
	Current bool
}

// databaseAdmin is implemented by dialects whose server hosts several
// databases that can be created and dropped over SQL.
type databaseAdmin interface {
	databases(ctx context.Context, q Querier) ([]DatabaseInfo, error)
	createDatabase(name string) string
	dropDatabase(name string) string
}

// HasDatabases reports whether the connection kind lists, creates and drops
// databases on the server.
func (d *DB) HasDatabases() bool {
	_, ok := d.dialect.(databaseAdmin)
	return ok
}

// Databases lists the databases of the server.
func (d *DB) Databases(ctx context.Context) ([]DatabaseInfo, error) {
	admin, ok := d.dialect.(databaseAdmin)
	if !ok {
		return nil, ErrUnsupported
	}
	return admin.databases(ctx, d.sql)
}

// CreateDatabase creates an empty database.
func (d *DB) CreateDatabase(ctx context.Context, name string) error {
	admin, ok := d.dialect.(databaseAdmin)
	if !ok {
		return ErrUnsupported
	}
	if d.denyWrites {
		return ErrReadOnly
	}
	if err := ValidName(name); err != nil {
		return err
	}
	_, err := d.exec(ctx, d.sql, admin.createDatabase(name))
	return err
}

// DropDatabase removes a database. The database this connection uses cannot
// be dropped, and the name must exist on the server.
func (d *DB) DropDatabase(ctx context.Context, name string) error {
	admin, ok := d.dialect.(databaseAdmin)
	if !ok {
		return ErrUnsupported
	}
	if d.denyWrites {
		return ErrReadOnly
	}
	list, err := admin.databases(ctx, d.sql)
	if err != nil {
		return err
	}
	for _, database := range list {
		if database.Name != name {
			continue
		}
		if database.Current {
			return fmt.Errorf("%w: %q is the database this connection uses", ErrBadValue, name)
		}
		_, err := d.exec(ctx, d.sql, admin.dropDatabase(name))
		return err
	}
	return fmt.Errorf("%w: database %q", ErrNotFound, name)
}

// CreateSQLiteFile creates an empty SQLite database inside dir. It refuses to
// touch an existing file.
func CreateSQLiteFile(dir, name string) error {
	path, err := ResolveSQLitePath(dir, name)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: file %q", ErrExists, name)
		}
		return fmt.Errorf("create sqlite file: %w", err)
	}
	return file.Close()
}

// DeleteSQLiteFile removes a SQLite database and its journal files.
func DeleteSQLiteFile(dir, name string) error {
	path, err := ResolveSQLitePath(dir, name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("delete sqlite file: %w", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("delete sqlite file: %w", err)
		}
	}
	return nil
}

// ErrExists reports a name that is already taken.
var ErrExists = errors.New("already exists")
