package migsql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io/fs"
)

// connector is a connection pool such as *sql.DB.
type connector interface {
	Conn(ctx context.Context) (*sql.Conn, error)
}

// Migrate moves the database to the target version (Latest for the latest)
// by executing the files that Plan returns.
// progress, if not nil, is called with the name of each file before it is
// executed.
//
// If db is a connection pool such as *sql.DB (it has Conn(ctx)), Migrate
// takes one connection and does everything on it, from the planning to the
// last file, so that the statements depending on the session (SET, user
// variables, temporary tables, locks...) work as written. The connection is
// discarded at the end instead of being returned to the pool, so that the
// session state changed by the migrations does not leak to the application.
// A *sql.Conn or a *sql.Tx is used as it is.
//
// A wrapper of a connection pool without Conn(ctx) is used as it is: the
// statements may run on different connections.
//
// Do not use the same *sql.DB in progress if its connections are limited to
// one (SetMaxOpenConns(1)): Migrate holds the connection while calling it,
// so it waits forever.
func (ms *Migrations) Migrate(ctx context.Context, db DB, target int, progress func(file string)) error {
	if c, ok := db.(connector); ok {
		conn, err := c.Conn(ctx)
		if err != nil {
			return err
		}
		defer discard(conn)
		db = conn
	}

	files, err := ms.Plan(ctx, db, target)
	if err != nil {
		return err
	}
	for _, f := range files {
		if progress != nil {
			progress(f)
		}
		if err := ms.execFile(ctx, db, f); err != nil {
			return err
		}
	}
	return nil
}

// discard closes the connection without returning it to the pool.
func discard(conn *sql.Conn) {
	// database/sql closes the connection instead of returning it to the pool
	// when Raw returns driver.ErrBadConn. It is not broken, but its session
	// state must not be reused.
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close() // ErrConnDone: already closed by Raw
}

func (ms *Migrations) execFile(ctx context.Context, e Execer, name string) error {
	b, err := fs.ReadFile(ms.fsys, name)
	if err != nil {
		return err
	}
	for s := range ms.d.Statements(b) {
		if _, err := e.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}
