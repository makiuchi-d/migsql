package migsqltest_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/migsqltest"
	"github.com/makiuchi-d/migsql/tempdb/temppg"
)

// pgServer is shared by the tests: it empties the same database on each Open,
// so the tests using it must not run in parallel.
var pgServer = temppg.New()

func TestMain(m *testing.M) {
	code := m.Run()
	pgServer.Close()
	os.Exit(code)
}

func TestCheckPG(t *testing.T) {
	dir := filepath.Join("testdata", "pg", "check")
	tests := map[string]struct {
		dir  string
		num  int
		diff string
	}{
		"success-create": {"success", 10, ""},
		"success-insert": {"success", 20, ""},
		"diff-counter": {
			"counter", 20,
			"" +
				"sequence \"users_id_seq\" differs:\n" +
				" CREATE SEQUENCE \"users_id_seq\" AS integer START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 2147483647 CACHE 1\n" +
				"-SELECT setval('\"users_id_seq\"', 1, false)\n" +
				"+SELECT setval('\"users_id_seq\"', 2, true)",
		},
		"diff-record": {
			"record", 20,
			"" +
				"records in \"tags\" differs:\n" +
				"+('a', NULL)",
		},
		"diff-table": {
			"table", 20,
			`unexpected table "extra" found`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ms := load(t, filepath.Join(dir, test.dir), migsql.Postgres)
			diff, err := migsqltest.Check(t.Context(), io.Discard, pgServer.Open, ms, test.num)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(test.diff, diff); d != "" {
				t.Error(d)
			}
		})
	}
}

func TestCheckPGSnapshotDiffers(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join("testdata", "pg", "check", "success")
	copyFiles(t, src, dir,
		"000000_init.all.sql",
		"000010_create.up.sql", "000010_create.down.sql",
		"000020_insert.up.sql", "000020_insert.down.sql",
	)
	all, err := os.ReadFile(filepath.Join(src, "000020_insert.all.sql"))
	if err != nil {
		t.Fatal(err)
	}
	all = bytes.Replace(all, []byte("('b', 2)"), []byte("('b', 3)"), 1)
	if err := os.WriteFile(filepath.Join(dir, "000020_insert.all.sql"), all, 0666); err != nil {
		t.Fatal(err)
	}

	ms := load(t, dir, migsql.Postgres)
	diff, err := migsqltest.Check(t.Context(), io.Discard, pgServer.Open, ms, 20)
	if err != nil {
		t.Fatal(err)
	}
	exp := "" +
		"records in \"tags\" differs:\n" +
		"...\n" +
		" ('a', NULL)\n" +
		"-('b', 2)\n" +
		"+('b', 3)"
	if d := cmp.Diff(exp, diff); d != "" {
		t.Error(d)
	}
}

func TestSnapshotPG(t *testing.T) {
	dir := t.TempDir()
	copyFiles(t, filepath.Join("testdata", "pg", "check", "success"), dir,
		"000000_init.all.sql",
		"000010_create.up.sql", "000010_create.down.sql",
		"000020_insert.up.sql", "000020_insert.down.sql",
	)
	d := migsql.Postgres

	// expected state
	db, err := pgServer.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	execFiles(t, db, d, dir, "000000_init.all.sql", "000010_create.up.sql", "000020_insert.up.sql")
	exp := takeSnapshot(t, db, d)
	db.Close()

	ms := load(t, dir, d)
	var buf bytes.Buffer
	if err := migsqltest.Snapshot(t.Context(), io.Discard, &buf, pgServer.Open, ms, migsql.Latest); err != nil {
		t.Fatal(err)
	}
	file := "000020_insert.all.sql"
	if err := os.WriteFile(filepath.Join(dir, file), buf.Bytes(), 0666); err != nil {
		t.Fatal(err)
	}

	db, err = pgServer.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	execFiles(t, db, d, dir, file)
	ss := takeSnapshot(t, db, d)
	db.Close()
	if diff := migsqltest.Diff(exp, ss, migsqltest.DiffOptions{Ignores: snapshotIgnores}); diff != "" {
		t.Fatal("diff snapshot:\n" + diff)
	}

	// the same state always gives the same file
	ms = load(t, dir, d)
	var buf2 bytes.Buffer
	if err := migsqltest.Snapshot(t.Context(), io.Discard, &buf2, pgServer.Open, ms, migsql.Latest); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(withoutApplied(buf.Bytes()), withoutApplied(buf2.Bytes())) {
		t.Errorf("not deterministic:\n%s\n----\n%s", buf.Bytes(), buf2.Bytes())
	}
}
