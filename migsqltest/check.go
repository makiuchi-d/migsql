package migsqltest

import (
	"context"
	"io"
	"strings"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/dbstate"
)

// snapshotIgnores are the built-in ignores to verify a *.all.sql.
var snapshotIgnores = map[string][]string{"_migrations": {"applied"}}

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
