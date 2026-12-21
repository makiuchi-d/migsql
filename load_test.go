package migsql

import (
	"errors"
	"os"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"
)

func TestLoad(t *testing.T) {
	fsys := os.DirFS("testdata/load/migrations")
	ms, err := Load(fsys, MySQL)
	if err != nil {
		t.Fatal(err)
	}
	if ms.FS() != fsys {
		t.Error("FS() is not the given fs")
	}
	if ms.Dialect() != MySQL {
		t.Error("Dialect() is not the given dialect")
	}
	if n := ms.Last().Version; n != 4 {
		t.Errorf("Last().Version = %d wants 4", n)
	}

	type file struct {
		Name   string
		Exists bool
	}
	type result struct {
		Version       int
		Title         string
		Up, Down, All file
		Ignores       map[string][]string
	}
	res := func(m *Migration) result {
		var r result
		r.Version, r.Title = m.Version, m.Title
		r.Up.Name, r.Up.Exists = m.UpFile()
		r.Down.Name, r.Down.Exists = m.DownFile()
		r.All.Name, r.All.Exists = m.SnapshotFile()
		r.Ignores = m.Ignores()
		return r
	}
	empty := map[string][]string{}

	exp := []result{
		{
			4, "baz",
			file{"000004_baz.up.sql", true}, file{"000004_baz.down.sql", true}, file{"000004_baz.all.sql", false},
			map[string][]string{"mytable": {"ignore1", "ignore2"}},
		},
		{
			3, "bar",
			file{"000003_bar.up.sql", true}, file{"000003_bar.down.sql", true}, file{"000003_bar.all.sql", true},
			empty,
		},
		{
			1, "foo",
			file{"000001_foo.up.sql", true}, file{"000001_foo.down.sql", true}, file{"000001_foo.all.sql", false},
			empty,
		},
		{
			0, "init",
			file{"000000_init.up.sql", false}, file{"000000_init.down.sql", false}, file{"000000_init.all.sql", true},
			empty,
		},
	}
	var got []result
	for m := range ms.Backward() {
		got = append(got, res(m))
	}
	if d := cmp.Diff(exp, got); d != "" {
		t.Fatal(d)
	}

	if m, ok := ms.Find(3); !ok || m.Title != "bar" {
		t.Errorf("Find(3) = %v, %v", m, ok)
	}
	if m, ok := ms.Find(2); ok {
		t.Errorf("Find(2) = %v, %v", m, ok)
	}
}

func TestLoadFail(t *testing.T) {
	tests := map[string]error{
		"empty":       ErrNoMigration,
		"duplicate":   ErrDuplicateVersion,
		"mismatch":    ErrTitleMismatch,
		"upmissing":   ErrMissingFile,
		"downmissing": ErrMissingFile,
		"invalidform": ErrInvalidFormat,
	}
	for dir, exp := range tests {
		t.Run(dir, func(t *testing.T) {
			_, err := Load(os.DirFS("testdata/load/"+dir), MySQL)
			if !errors.Is(err, exp) {
				t.Errorf("%v wants %v", err, exp)
			}
		})
	}

	if _, err := Load(os.DirFS("testdata/load/migrations"), nil); err == nil {
		t.Error("nil dialect must be an error")
	}
}

func TestLoadIgnores(t *testing.T) {
	down, err := os.ReadFile("testdata/load/ignore/000001_ignore.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"000001_ignore.up.sql":   {Data: []byte("")},
		"000001_ignore.down.sql": {Data: down},
	}
	ms, err := Load(fsys, MySQL)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := ms.Find(1)
	exp := map[string][]string{
		"table1": {"column1", "column2"},
		"table2": {"*"},
	}
	if d := cmp.Diff(exp, m.Ignores()); d != "" {
		t.Fatal(d)
	}

	// Ignores returns a copy
	m.Ignores()["table1"][0] = "x"
	if d := cmp.Diff(exp, m.Ignores()); d != "" {
		t.Fatal(d)
	}
}

// TestLoadIgnoreMarker checks that the marker of the dialect is used.
func TestLoadIgnoreMarker(t *testing.T) {
	fsys := fstest.MapFS{
		"000001_a.up.sql":   {Data: []byte("")},
		"000001_a.down.sql": {Data: []byte("-- pigy:ignore t1.c1\n-- migy:ignore t2.c2\n")},
	}
	tests := map[string]struct {
		d   Dialect
		exp map[string][]string
	}{
		"mysql":    {MySQL, map[string][]string{"t2": {"c2"}}},
		"postgres": {Postgres, map[string][]string{"t1": {"c1"}}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ms, err := Load(fsys, test.d)
			if err != nil {
				t.Fatal(err)
			}
			m, _ := ms.Find(1)
			if d := cmp.Diff(test.exp, m.Ignores()); d != "" {
				t.Error(d)
			}
		})
	}
}
