package migsqltest

import (
	"context"
	"io"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/dbstate"
)

// Snapshot applies the migrations up to ver (Latest for the latest) and
// writes the state as a SQL file to out: the body of the *.all.sql of ver.
// The snapshot of ver itself is not used even if it exists.
// The progress is written to logw, if not nil.
//
// The errors on ver are the same as Check.
func Snapshot(ctx context.Context, ms *migsql.Migrations, ver int, openDB OpenFunc, out, logw io.Writer) error {
	mig, prev, err := target(ms, ver)
	if err != nil {
		return err
	}
	up, _ := mig.UpFile()

	s, err := open(ctx, ms, openDB)
	if err != nil {
		return err
	}
	defer s.Close()

	if err := s.migrate(ctx, prev, logw); err != nil {
		return err
	}
	if err := s.apply(ctx, up, logw); err != nil {
		return err
	}
	st, err := s.state(ctx)
	if err != nil {
		return err
	}
	return dbstate.Dump(out, st)
}
