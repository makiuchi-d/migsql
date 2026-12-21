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

// Check checks that the up/down migration of ver (Latest for the latest) is
// reversible, and that its *.all.sql, if exists, reproduces the state after
// the up migration.
// It returns the differences found, or "" if none.
// The progress is written to logw, if not nil.
func Check(ctx context.Context, ms *migsql.Migrations, ver int, openDB OpenFunc, logw io.Writer) (string, error) {
	mig, prev, err := target(ms, ver)
	if err != nil {
		return "", err
	}
	up, _ := mig.UpFile()
	down, _ := mig.DownFile()

	s, err := open(ctx, ms, openDB)
	if err != nil {
		return "", err
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()

	if err := s.migrate(ctx, prev, logw); err != nil {
		return "", err
	}
	ss1, err := s.snapshot(ctx)
	if err != nil {
		return "", err
	}

	info(logw, "---- up/down")
	if err := s.apply(ctx, up, logw); err != nil {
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
	if err := s.apply(ctx, down, logw); err != nil {
		return "", err
	}
	ss3, err := s.snapshot(ctx)
	if err != nil {
		return "", err
	}
	info(logw, "checking...")
	if diff := Diff(ss1, ss3, DiffOptions{Ignores: mig.Ignores()}); diff != "" {
		return strings.TrimSuffix(diff, "\n"), nil
	}
	info(logw, "ok")

	if !hasSnapshot {
		return "", nil
	}

	info(logw, "---- snapshot")
	s.Close()
	s = nil
	s2, err := open(ctx, ms, openDB)
	if err != nil {
		return "", err
	}
	defer s2.Close()
	if err := s2.apply(ctx, all, logw); err != nil {
		return "", err
	}
	ss4, err := s2.snapshot(ctx)
	if err != nil {
		return "", err
	}
	info(logw, "checking...")
	if diff := Diff(ss2, ss4, DiffOptions{Ignores: snapshotIgnores}); diff != "" {
		return strings.TrimSuffix(diff, "\n"), nil
	}
	info(logw, "ok")
	return "", nil
}
