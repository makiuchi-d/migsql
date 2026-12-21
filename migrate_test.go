package migsql_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/tempdb/tempmysql"
	"github.com/makiuchi-d/migsql/tempdb/temppg"
)

func load(t *testing.T, dir string, d migsql.Dialect) *migsql.Migrations {
	t.Helper()
	ms, err := migsql.Load(os.DirFS(dir), d)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func openMySQL(t *testing.T) *sql.DB {
	t.Helper()
	db, err := tempmysql.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// openDump returns a temporary database where the dump file is applied.
func openDump(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := openMySQL(t)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for s := range migsql.MySQL.Statements(b) {
		if _, err := db.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestPlanMySQL(t *testing.T) {
	dir := filepath.Join("testdata", "mysql", "list")
	ms := load(t, dir, migsql.MySQL)
	dbempty := openMySQL(t)
	db30 := openDump(t, filepath.Join(dir, "000030_third.all.sql"))

	tests := map[string]struct {
		db  *sql.DB
		ver int
		exp []string
	}{
		"empty->20":     {dbempty, 20, []string{"000000_init.all.sql", "000010_first.up.sql", "000020_second.up.sql"}},
		"empty->30":     {dbempty, 30, []string{"000030_third.all.sql"}},
		"empty->latest": {dbempty, migsql.Latest, []string{"000030_third.all.sql", "000040_fourth.up.sql", "000050_fifth.up.sql"}},
		"30->50":        {db30, 50, []string{"000040_fourth.up.sql", "000050_fifth.up.sql"}},
		"30->10":        {db30, 10, []string{"000030_third.down.sql", "000020_second.down.sql"}},
		"30->30":        {db30, 30, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			files, err := ms.Plan(t.Context(), test.db, test.ver)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(test.exp, files); d != "" {
				t.Error(d)
			}
		})
	}

	if _, err := ms.Plan(t.Context(), dbempty, 15); !errors.Is(err, migsql.ErrVersionNotFound) {
		t.Errorf("no target: %v", err)
	}
}

func TestPlanNoRecord(t *testing.T) {
	ms := load(t, filepath.Join("testdata", "mysql", "list"), migsql.MySQL)
	db := openMySQL(t)
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE _migrations (id INTEGER NOT NULL, applied DATETIME, title VARCHAR(255), PRIMARY KEY (id))"); err != nil {
		t.Fatal(err)
	}
	if _, err := ms.Plan(t.Context(), db, migsql.Latest); !errors.Is(err, migsql.ErrNoMigrationRecord) {
		t.Errorf("Plan: %v", err)
	}
	if _, err := ms.CurrentVersion(t.Context(), db); !errors.Is(err, migsql.ErrNoMigrationRecord) {
		t.Errorf("CurrentVersion: %v", err)
	}
}

func TestMigrateMySQL(t *testing.T) {
	ms := load(t, filepath.Join("testdata", "mysql", "apply"), migsql.MySQL)
	db := openMySQL(t)

	if _, err := ms.CurrentVersion(t.Context(), db); !errors.Is(err, migsql.ErrNoMigrationTable) {
		t.Fatalf("CurrentVersion of empty: %v", err)
	}

	tests := []struct {
		name   string
		ver    int
		result int
		files  []string
	}{
		{"empty->20", 20, 20, []string{"000000_init.all.sql", "000010_first.up.sql", "000020_second.up.sql"}},
		{"20->latest", migsql.Latest, 30, []string{"000030_third.up.sql"}},
		{"30->10", 10, 10, []string{"000030_third.down.sql", "000020_second.down.sql"}},
		{"10->10 (nothing to do)", 10, 10, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var files []string
			err := ms.Migrate(t.Context(), db, test.ver, func(f string) { files = append(files, f) })
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(test.files, files); d != "" {
				t.Errorf("progress: %v", d)
			}
			ver, err := ms.CurrentVersion(t.Context(), db)
			if err != nil {
				t.Fatal(err)
			}
			if ver != test.result {
				t.Fatalf("current version = %v, wants %v", ver, test.result)
			}
		})
	}

	// nil progress
	if err := ms.Migrate(t.Context(), db, migsql.Latest, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateConnOrTx(t *testing.T) {
	ms := load(t, filepath.Join("testdata", "mysql", "apply"), migsql.MySQL)
	db := openMySQL(t)

	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := ms.Migrate(t.Context(), conn, 20, nil); err != nil {
		t.Fatal(err)
	}
	// a *sql.Conn is not closed by Migrate
	if err := conn.PingContext(t.Context()); err != nil {
		t.Fatalf("conn is closed: %v", err)
	}
	_ = conn.Close()

	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ms.Migrate(t.Context(), tx, 30, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if ver, err := ms.CurrentVersion(t.Context(), db); err != nil || ver != 30 {
		t.Fatalf("current version = %v (%v), wants 30", ver, err)
	}
}

// TestMigrateSession checks that Migrate runs all files on one connection,
// and that the connection is not returned to the pool.
func TestMigrateSession(t *testing.T) {
	fsys := fstest.MapFS{
		"000000_init.all.sql": {Data: []byte(`
CREATE TABLE _migrations (id INTEGER NOT NULL, applied DATETIME, title VARCHAR(255), PRIMARY KEY (id));
INSERT INTO _migrations (id, applied, title) VALUES (0, now(), 'init');
`)},
		"000010_set.up.sql": {Data: []byte(`
INSERT INTO _migrations (id, applied, title) VALUES (10, now(), 'set');
SET @x = 42;
`)},
		"000010_set.down.sql": {Data: []byte(`DELETE FROM _migrations WHERE id = 10;`)},
		"000020_use.up.sql": {Data: []byte(`
INSERT INTO _migrations (id, applied, title) VALUES (20, now(), 'use');
CREATE TABLE t (v INTEGER);
INSERT INTO t (v) VALUES (@x);
`)},
		"000020_use.down.sql": {Data: []byte(`DELETE FROM _migrations WHERE id = 20; DROP TABLE t;`)},
	}
	ms, err := migsql.Load(fsys, migsql.MySQL)
	if err != nil {
		t.Fatal(err)
	}

	// no idle connection: a statement on the pool always gets a new session.
	db := openMySQL(t)
	db.SetMaxIdleConns(0)
	if err := ms.Migrate(t.Context(), db, migsql.Latest, nil); err != nil {
		t.Fatal(err)
	}
	var v sql.NullInt64
	if err := db.QueryRowContext(t.Context(), "SELECT v FROM t").Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v.Int64 != 42 {
		t.Errorf("t.v = %v, wants 42: the files ran on different connections", v)
	}

	// one connection: it is reused if returned to the pool.
	db = openMySQL(t)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := ms.Migrate(t.Context(), db, migsql.Latest, nil); err != nil {
		t.Fatal(err)
	}
	var x sql.NullInt64
	if err := db.QueryRowContext(t.Context(), "SELECT @x").Scan(&x); err != nil {
		t.Fatal(err)
	}
	if x.Valid {
		t.Errorf("@x = %v: the session of Migrate leaks to the pool", x.Int64)
	}
}

func TestStatusMySQL(t *testing.T) {
	dir := filepath.Join("testdata", "mysql", "status")
	ms := load(t, dir, migsql.MySQL)
	db30 := openDump(t, filepath.Join(dir, "000030_third.all.sql"))
	dbempty := openMySQL(t)

	type result struct {
		Version int
		Title   string
		Applied string
		DBTitle string
	}
	notApplied := []result{
		{0, "init", "", ""},
		{10, "first", "", ""},
		{30, "third", "", ""},
	}
	tests := map[string]struct {
		q   migsql.Querier
		exp []result
	}{
		"nil":       {nil, notApplied},
		"typed nil": {(*sql.DB)(nil), notApplied},
		"empty":     {dbempty, notApplied},
		"30": {db30, []result{
			{0, "init", "2025-09-07 19:07:50", ""},
			{10, "first", "2025-09-07 19:07:50", "firstdb"},
			{20, "second", "2025-09-07 19:07:50", ""},
			{30, "third", "2025-09-07 19:08:47", ""},
		}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			sts, err := ms.Status(t.Context(), test.q)
			if err != nil {
				t.Fatal(err)
			}
			var got []result
			for _, st := range sts {
				r := result{Version: st.Migration.Version, Title: st.Migration.Title, DBTitle: st.DBTitle}
				if st.IsApplied() {
					r.Applied = st.Applied.Format(time.DateTime)
				}
				got = append(got, r)
			}
			if d := cmp.Diff(test.exp, got); d != "" {
				t.Error(d)
			}
		})
	}

	// the migration only in the database has no file
	sts, _ := ms.Status(t.Context(), db30)
	if _, ok := sts[2].Migration.UpFile(); ok {
		t.Errorf("000020 must have no file")
	}
}

func TestMigratePG(t *testing.T) {
	srv := temppg.New()
	defer func() { _ = srv.Close() }()
	db, err := srv.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	ms := load(t, filepath.Join("testdata", "pg", "apply"), migsql.Postgres)
	files, err := ms.Plan(t.Context(), db, migsql.Latest)
	if err != nil {
		t.Fatal(err)
	}
	// starts from the latest *.all.sql
	if d := cmp.Diff([]string{"000020_insert.all.sql"}, files); d != "" {
		t.Error(d)
	}

	tests := []struct {
		name   string
		ver    int
		result int
	}{
		{"empty->10", 10, 10},
		{"10->20(latest)", migsql.Latest, 20},
		{"20->0", 0, 0},
		{"0->0 (nothing to do)", 0, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := ms.Migrate(t.Context(), db, test.ver, nil); err != nil {
				t.Fatal(err)
			}
			ver, err := ms.CurrentVersion(t.Context(), db)
			if err != nil {
				t.Fatal(err)
			}
			if ver != test.result {
				t.Fatalf("current version = %v, wants %v", ver, test.result)
			}
		})
	}

	sts, err := ms.Status(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if sts[1].Migration.Version != 10 || sts[1].IsApplied() {
		t.Errorf("000010 must not be applied: %+v", sts[1])
	}
}

func TestMigrateExecError(t *testing.T) {
	ms, err := migsql.Load(fstest.MapFS{
		"000000_init.all.sql": {Data: []byte(`CREATE TABLE _migrations (id INTEGER NOT NULL PRIMARY KEY, applied DATETIME, title VARCHAR(255));
INSERT INTO _migrations (id, applied, title) VALUES (0, now(), 'init');
`)},
		"000010_bad.up.sql": {Data: []byte(`INSERT INTO _migrations (id, applied, title) VALUES (10, now(), 'bad');
SELECT *
  FROM no_such_table;
`)},
		"000010_bad.down.sql": {Data: []byte("DELETE FROM _migrations WHERE id = 10;\n")},
	}, migsql.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	err = ms.Migrate(t.Context(), openMySQL(t), migsql.Latest, nil)

	var ee *migsql.ExecError
	if !errors.As(err, &ee) {
		t.Fatalf("must be an ExecError: %v", err)
	}
	if ee.File != "000010_bad.up.sql" || ee.Index != 2 || ee.Stmt != "SELECT *\n  FROM no_such_table" || ee.Err == nil {
		t.Errorf("ExecError = %#v", ee)
	}
	t.Log(err)
}
