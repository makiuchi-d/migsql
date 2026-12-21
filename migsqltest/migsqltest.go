// Package migsqltest is the tools to verify the migrations: whether an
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
		fmt.Fprintln(logw, a...)
	}
}

// target returns the migration of num (Latest for the latest) and the number
// of the migration just before it.
func target(ms *migsql.Migrations, num int) (*migsql.Migration, int, error) {
	var mig *migsql.Migration
	for m := range ms.Backward() {
		if mig != nil {
			if _, ok := mig.UpFile(); !ok {
				return nil, 0, fmt.Errorf("no up/down migration: number=%06d", mig.Number)
			}
			return mig, m.Number, nil
		}
		if num == migsql.Latest || m.Number == num {
			mig = m
		}
	}
	if mig == nil {
		return nil, 0, fmt.Errorf("%w: number=%06d", migsql.ErrNoMigration, num)
	}
	return nil, 0, errors.New("no migration to process")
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
		db.Close()
		return nil, err
	}
	return &session{ms: ms, db: db, conn: conn}, nil
}

func (s *session) Close() {
	s.conn.Close()
	s.db.Close()
}

// apply executes the file. The progress is written to logw, if not nil.
func (s *session) apply(ctx context.Context, file string, logw io.Writer) error {
	info(logw, "applying:", file)
	b, err := fs.ReadFile(s.ms.FS(), file)
	if err != nil {
		return err
	}
	for stmt := range s.ms.Dialect().Statements(b) {
		if _, err := s.conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

// migrate restores the state of num on the empty database.
// The progress is written to logw, if not nil.
func (s *session) migrate(ctx context.Context, num int, logw io.Writer) error {
	files, err := s.ms.Plan(ctx, s.conn, num)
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

func (s *session) snapshot(ctx context.Context) (*dbstate.Snapshot, error) {
	return s.ms.Dialect().TakeSnapshot(ctx, s.conn)
}
