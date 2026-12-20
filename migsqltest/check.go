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
	"strings"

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

// snapshotIgnores are the built-in ignores to verify a *.all.sql.
var snapshotIgnores = map[string][]string{"_migrations": {"applied"}}

func info(w io.Writer, a ...any) {
	fmt.Fprintln(w, a...)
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
	w    io.Writer
	ms   *migsql.Migrations
	db   *sql.DB
	conn *sql.Conn
}

func open(ctx context.Context, w io.Writer, openDB OpenFunc, ms *migsql.Migrations) (*session, error) {
	db, err := openDB(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &session{w: w, ms: ms, db: db, conn: conn}, nil
}

func (s *session) Close() {
	s.conn.Close()
	s.db.Close()
}

// apply executes the files.
func (s *session) apply(ctx context.Context, files ...string) error {
	for _, f := range files {
		info(s.w, "applying:", f)
		b, err := fs.ReadFile(s.ms.FS(), f)
		if err != nil {
			return err
		}
		for stmt := range s.ms.Dialect().Statements(b) {
			if _, err := s.conn.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
		}
	}
	return nil
}

// migrate restores the state of num on the empty database.
func (s *session) migrate(ctx context.Context, num int) error {
	files, err := s.ms.Plan(ctx, s.conn, num)
	if err != nil {
		return err
	}
	return s.apply(ctx, files...)
}

func (s *session) snapshot(ctx context.Context) (*dbstate.Snapshot, error) {
	return s.ms.Dialect().TakeSnapshot(ctx, s.conn)
}

// Check checks that the up/down migration of num (Latest for the latest) is
// reversible, and that its *.all.sql, if exists, reproduces the state after
// the up migration.
// It returns the differences found, or "" if none.
// The progress is written to w.
func Check(ctx context.Context, w io.Writer, openDB OpenFunc, ms *migsql.Migrations, num int) (string, error) {
	mig, prev, err := target(ms, num)
	if err != nil {
		return "", err
	}
	up, _ := mig.UpFile()
	down, _ := mig.DownFile()

	s, err := open(ctx, w, openDB, ms)
	if err != nil {
		return "", err
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()

	if err := s.migrate(ctx, prev); err != nil {
		return "", err
	}
	ss1, err := s.snapshot(ctx)
	if err != nil {
		return "", err
	}

	info(w, "---- up/down")
	if err := s.apply(ctx, up); err != nil {
		return "", err
	}
	all, hasSnapshot := mig.SnapshotFile()
	var ss2 *dbstate.Snapshot
	if hasSnapshot {
		ss2, err = s.snapshot(ctx)
		if err != nil {
			return "", err
		}
	}
	if err := s.apply(ctx, down); err != nil {
		return "", err
	}
	ss3, err := s.snapshot(ctx)
	if err != nil {
		return "", err
	}
	info(w, "checking...")
	if diff := Diff(ss1, ss3, DiffOptions{Ignores: mig.Ignores()}); diff != "" {
		return strings.TrimSuffix(diff, "\n"), nil
	}
	info(w, "ok")

	if !hasSnapshot {
		return "", nil
	}

	info(w, "---- snapshot")
	s.Close()
	s = nil
	s2, err := open(ctx, w, openDB, ms)
	if err != nil {
		return "", err
	}
	defer s2.Close()
	if err := s2.apply(ctx, all); err != nil {
		return "", err
	}
	ss4, err := s2.snapshot(ctx)
	if err != nil {
		return "", err
	}
	info(w, "checking...")
	if diff := Diff(ss2, ss4, DiffOptions{Ignores: snapshotIgnores}); diff != "" {
		return strings.TrimSuffix(diff, "\n"), nil
	}
	info(w, "ok")
	return "", nil
}

// Snapshot applies the migrations up to num (Latest for the latest) and
// writes the state as a SQL file to out: the body of the *.all.sql of num.
// The snapshot of num itself is not used even if exists.
// The progress is written to w.
func Snapshot(ctx context.Context, w, out io.Writer, openDB OpenFunc, ms *migsql.Migrations, num int) error {
	mig, prev, err := target(ms, num)
	if err != nil {
		return err
	}
	up, _ := mig.UpFile()

	s, err := open(ctx, w, openDB, ms)
	if err != nil {
		return err
	}
	defer s.Close()

	if err := s.migrate(ctx, prev); err != nil {
		return err
	}
	if err := s.apply(ctx, up); err != nil {
		return err
	}
	ss, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	return dbstate.Dump(out, ss)
}
