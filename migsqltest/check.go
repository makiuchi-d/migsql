package migsqltest

import (
	"context"
	"io"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/dbstate"
)

// snapshotIgnores are the built-in ignores to verify a *.all.sql.
var snapshotIgnores = map[string][]string{"_migrations": {"applied"}}

// Check checks that the up/down migration of ver (Latest for the latest) is
// reversible, and that its *.all.sql, if it exists, reproduces the state after
// the up migration.
// It returns the differences found, or nil if none.
// The progress is written to logw, if not nil.
//
// It returns ErrNothingToCheck if ver is the first migration (e.g. only the
// initial migration exists), migsql.ErrNoUpDown if ver has no up/down files,
// and migsql.ErrVersionNotFound if ver is not in the files.
func Check(ctx context.Context, ms *migsql.Migrations, ver int, openDB OpenFunc, logw io.Writer) (Differences, error) {
	mig, prev, err := target(ms, ver)
	if err != nil {
		return nil, err
	}
	up, _ := mig.UpFile()
	down, _ := mig.DownFile()

	s, err := open(ctx, ms, openDB)
	if err != nil {
		return nil, err
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()

	if err := s.migrate(ctx, prev, logw); err != nil {
		return nil, err
	}
	stBase, err := s.state(ctx)
	if err != nil {
		return nil, err
	}

	info(logw, "---- up/down")
	if err := s.apply(ctx, up, logw); err != nil {
		return nil, err
	}
	all, hasSS := mig.SnapshotFile()
	var stUp *dbstate.State
	if hasSS {
		stUp, err = s.state(ctx)
		if err != nil {
			return nil, err
		}
	}
	if err := s.apply(ctx, down, logw); err != nil {
		return nil, err
	}
	stUpDown, err := s.state(ctx)
	if err != nil {
		return nil, err
	}
	info(logw, "checking...")
	if diff := Diff(stBase, stUpDown, DiffOptions{Ignores: mig.Ignores()}); diff != nil {
		return diff, nil
	}
	info(logw, "ok")

	if !hasSS {
		return nil, nil
	}

	info(logw, "---- snapshot")
	s.Close()
	s = nil
	s2, err := open(ctx, ms, openDB)
	if err != nil {
		return nil, err
	}
	defer s2.Close()
	if err := s2.apply(ctx, all, logw); err != nil {
		return nil, err
	}
	stAll, err := s2.state(ctx)
	if err != nil {
		return nil, err
	}
	info(logw, "checking...")
	if diff := Diff(stUp, stAll, DiffOptions{Ignores: snapshotIgnores}); diff != nil {
		return diff, nil
	}
	info(logw, "ok")
	return nil, nil
}
