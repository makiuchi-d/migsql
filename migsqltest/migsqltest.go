// Package migsqltest provides the tools to verify the migrations: whether an
// up/down migration is reversible, and whether a snapshot (*.all.sql)
// reproduces the state. It also generates the snapshots.
//
// The temporary databases are given by an OpenFunc. tempdb/tempmysql and
// tempdb/temppg provide in-process databases; a real database server can be
// used as well.
package migsqltest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/dbstate"
)

// OpenFunc returns an empty database.
// The database returned before is not used anymore when it is called again.
// The caller (Check, Snapshot) closes the returned database.
//
// To use a real database server, drop and create the database, then open it:
//
//	func(ctx context.Context) (*sql.DB, error) {
//		if _, err := admin.ExecContext(ctx, "DROP DATABASE IF EXISTS chk"); err != nil {
//			return nil, err
//		}
//		if _, err := admin.ExecContext(ctx, "CREATE DATABASE chk"); err != nil {
//			return nil, err
//		}
//		return sql.Open("mysql", "user:pass@tcp(localhost)/chk")
//	}
type OpenFunc func(ctx context.Context) (*sql.DB, error)

// info writes the progress to logw, if not nil.
func info(logw io.Writer, a ...any) {
	if logw != nil {
		_, _ = fmt.Fprintln(logw, a...)
	}
}

// ErrNothingToCheck means that the target is the first migration: there is
// no migration before it to start from.
var ErrNothingToCheck = errors.New("nothing to check")

// target returns the migration of ver (Latest for the latest) and the version
// of the migration just before it.
func target(ms *migsql.Migrations, ver int) (*migsql.Migration, int, error) {
	var mig *migsql.Migration
	for m := range ms.Backward() {
		if mig != nil {
			if _, ok := mig.UpFile(); !ok {
				return nil, 0, fmt.Errorf("%w: %06d", migsql.ErrNoUpDown, mig.Version)
			}
			return mig, m.Version, nil
		}
		if ver == migsql.Latest || m.Version == ver {
			mig = m
		}
	}
	if mig == nil {
		return nil, 0, fmt.Errorf("%w: %06d", migsql.ErrVersionNotFound, ver)
	}
	return nil, 0, fmt.Errorf("%w: %06d", ErrNothingToCheck, mig.Version)
}

// session is a temporary database pinned to a connection.
type session struct {
	ms   *migsql.Migrations
	db   *sql.DB
	conn *sql.Conn
}

func open(ctx context.Context, ms *migsql.Migrations, openDB OpenFunc) (*session, error) {
	db, err := openDB(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &session{ms: ms, db: db, conn: conn}, nil
}

func (s *session) Close() {
	_ = s.conn.Close()
	_ = s.db.Close()
}

// apply executes the file. The progress is written to logw, if not nil.
func (s *session) apply(ctx context.Context, file string, logw io.Writer) error {
	info(logw, "applying:", file)
	b, err := fs.ReadFile(s.ms.FS(), file)
	if err != nil {
		return err
	}
	i := 0
	for stmt := range s.ms.Dialect().Statements(b) {
		i++
		if _, err := s.conn.ExecContext(ctx, stmt); err != nil {
			return &migsql.ExecError{File: file, Index: i, Stmt: stmt, Err: err}
		}
	}
	return nil
}

// migrate restores the state of ver on the empty database.
// The progress is written to logw, if not nil.
func (s *session) migrate(ctx context.Context, ver int, logw io.Writer) error {
	files, err := s.ms.Plan(ctx, s.conn, ver)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := s.apply(ctx, f, logw); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) state(ctx context.Context) (*dbstate.State, error) {
	return s.ms.Dialect().ReadState(ctx, s.conn)
}
