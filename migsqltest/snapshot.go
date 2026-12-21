package migsqltest

import (
	"context"
	"io"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/dbstate"
)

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
