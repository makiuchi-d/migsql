package migsqltest_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/dbstate"
	"github.com/makiuchi-d/migsql/migsqltest"
	"github.com/makiuchi-d/migsql/tempdb/tempmysql"
)

// snapshotIgnores are the ignores to compare a state restored from a *.all.sql.
var snapshotIgnores = map[string][]string{"_migrations": {"applied"}}

func load(t *testing.T, dir string, d migsql.Dialect) *migsql.Migrations {
	t.Helper()
	ms, err := migsql.Load(os.DirFS(dir), d)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func copyFiles(t *testing.T, src, dst string, files ...string) {
	t.Helper()
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(src, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, f), b, 0666); err != nil {
			t.Fatal(err)
		}
	}
}

// execFiles executes the files in dir.
func execFiles(t *testing.T, db *sql.DB, d migsql.Dialect, dir string, files ...string) {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		for s := range d.Statements(b) {
			if _, err := conn.ExecContext(t.Context(), s); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
		}
	}
}

func readState(t *testing.T, db *sql.DB, d migsql.Dialect) *dbstate.State {
	t.Helper()
	st, err := d.ReadState(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// withoutApplied removes the timestamps of '_migrations.applied'
func withoutApplied(b []byte) []byte {
	var out [][]byte
	for _, l := range bytes.Split(b, []byte("\n")) {
		if i := bytes.Index(l, []byte(", '20")); i >= 0 {
			l = l[:i]
		}
		out = append(out, l)
	}
	return bytes.Join(out, []byte("\n"))
}

func TestCheckMySQL(t *testing.T) {
	dir := filepath.Join("testdata", "mysql", "check")
	tests := map[string]struct {
		dir  string
		ver  int
		diff string
	}{
		"success-create":     {"success", 10, ""},
		"success-alter-add":  {"success", 20, ""},
		"success-insert":     {"success", 30, ""},
		"success-alter-drop": {"success", 40, ""},
		"success-nothing":    {"success", 50, ""},
		"success-latest":     {"success", migsql.Latest, ""},
		"diff-table": {
			"table", 10,
			`unexpected table "table1" found`,
		},
		"diff-schema": {
			"schema", 20,
			"" +
				"table \"table1\" differs:\n" +
				"...\n" +
				"   `val` text NOT NULL DEFAULT '',\n" +
				"+  `val2` int DEFAULT '0',\n" +
				"   PRIMARY KEY (`id`)\n" +
				"...",
		},
		"diff-record": {
			"record", 30,
			"" +
				"records in \"table1\" differs:\n" +
				"+(2, 'bbb', 20)",
		},
		"diff-snapshot": {
			"snapshot", 30,
			"" +
				"records in \"table1\" differs:\n" +
				" (1, 'aaa', 10)\n" +
				"-(2, 'bbb', 200)\n" +
				"+(2, 'bbb', 20)\n" +
				" (3, 'ccc', 30)",
		},
		"diff-column": {
			"column", 40,
			"" +
				"records in \"table1\" differs:\n" +
				"-(1, 'aaa', 10)\n" +
				"-(2, 'bbb', 20)\n" +
				"-(3, 'ccc', 30)\n" +
				"+(1, '', 10)\n" +
				"+(2, '', 20)\n" +
				"+(3, '', 30)",
		},
		"diff-drop": {
			"drop", 50,
			`missing table "table1"`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ms := load(t, filepath.Join(dir, test.dir), migsql.MySQL)
			diff, err := migsqltest.Check(t.Context(), ms, test.ver, tempmysql.Open, nil)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(test.diff, diff.String()); d != "" {
				t.Error(d)
			}
		})
	}
}

func TestCheckFail(t *testing.T) {
	ms := load(t, filepath.Join("testdata", "mysql", "check", "success"), migsql.MySQL)
	tests := map[string]struct {
		ver int
		err error
	}{
		"no migration": {15, migsql.ErrVersionNotFound},
		"no previous":  {0, migsqltest.ErrNothingToCheck},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := migsqltest.Check(t.Context(), ms, test.ver, tempmysql.Open, nil)
			if !errors.Is(err, test.err) {
				t.Fatalf("error = %v, wants %v", err, test.err)
			}
		})
	}
}

func TestSnapshotMySQL(t *testing.T) {
	dir := t.TempDir()
	copyFiles(t, filepath.Join("testdata", "mysql", "snapshot"), dir,
		"000000_init.all.sql",
		"000010_create_users.up.sql",
		"000010_create_users.down.sql",
		"000020_alter_users.up.sql",
		"000020_alter_users.down.sql",
	)
	d := migsql.MySQL

	// expected states
	db, err := tempmysql.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	execFiles(t, db, d, dir, "000000_init.all.sql", "000010_create_users.up.sql")
	st10 := readState(t, db, d)
	execFiles(t, db, d, dir, "000020_alter_users.up.sql")
	st20 := readState(t, db, d)
	_ = db.Close()

	tests := []struct {
		name string
		ver  int
		file string
		exp  *dbstate.State
	}{
		{"snapshot10", 10, "000010_create_users.all.sql", st10},
		{"snapshot20", migsql.Latest, "000020_alter_users.all.sql", st20},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ms := load(t, dir, d)

			var buf bytes.Buffer
			if err := migsqltest.Snapshot(t.Context(), ms, test.ver, tempmysql.Open, &buf, nil); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, test.file), buf.Bytes(), 0666); err != nil {
				t.Fatal(err)
			}

			db, err := tempmysql.Open(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			execFiles(t, db, d, dir, test.file)
			st := readState(t, db, d)
			if diff := migsqltest.Diff(test.exp, st, migsqltest.DiffOptions{Ignores: snapshotIgnores}); diff != nil {
				t.Fatalf("diff snapshot:\n%v", diff)
			}

			// the same state always gives the same file,
			// even if the snapshot of the version exists now.
			ms = load(t, dir, d)
			var buf2 bytes.Buffer
			if err := migsqltest.Snapshot(t.Context(), ms, test.ver, tempmysql.Open, &buf2, nil); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(withoutApplied(buf.Bytes()), withoutApplied(buf2.Bytes())) {
				t.Errorf("not deterministic:\n%s\n----\n%s", buf.Bytes(), buf2.Bytes())
			}
		})
	}
}

// TestCheckOpenFunc checks that Check opens the databases by the OpenFunc
// and closes them.
func TestCheckOpenFunc(t *testing.T) {
	ms := load(t, filepath.Join("testdata", "mysql", "check", "success"), migsql.MySQL)
	var dbs []*sql.DB
	open := func(ctx context.Context) (*sql.DB, error) {
		db, err := tempmysql.Open(ctx)
		dbs = append(dbs, db)
		return db, err
	}
	diff, err := migsqltest.Check(t.Context(), ms, 30, open, nil) // with a snapshot
	if err != nil {
		t.Fatal(err)
	}
	if diff != nil {
		t.Fatal(diff)
	}
	if len(dbs) != 2 {
		t.Fatalf("opened %d databases, wants 2", len(dbs))
	}
	for i, db := range dbs {
		if err := db.PingContext(t.Context()); err == nil {
			t.Errorf("database %d is not closed", i)
		}
	}
}

func TestCheckNothingToCheck(t *testing.T) {
	dir := t.TempDir()
	copyFiles(t, filepath.Join("testdata", "mysql", "snapshot"), dir, "000000_init.all.sql")
	ms := load(t, dir, migsql.MySQL)

	if _, err := migsqltest.Check(t.Context(), ms, migsql.Latest, tempmysql.Open, nil); !errors.Is(err, migsqltest.ErrNothingToCheck) {
		t.Errorf("Check: %v", err)
	}
	if err := migsqltest.Snapshot(t.Context(), ms, migsql.Latest, tempmysql.Open, io.Discard, nil); !errors.Is(err, migsqltest.ErrNothingToCheck) {
		t.Errorf("Snapshot: %v", err)
	}
	if _, err := migsqltest.Check(t.Context(), ms, 10, tempmysql.Open, nil); !errors.Is(err, migsql.ErrVersionNotFound) {
		t.Errorf("Check 10: %v", err)
	}
}
