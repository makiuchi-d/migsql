package dbstate

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func table(name string, stmts ...string) *Object {
	return &Object{Kind: KindTable, Name: name, Stmts: stmts}
}

func TestSortObjects(t *testing.T) {
	objs := []*Object{
		{Kind: KindTable, Name: "a", Deps: []Ref{{KindTable, "c"}, {KindTable, "a"}}},
		{Kind: KindTable, Name: "b"},
		{Kind: KindSequence, Name: "z_seq", Deps: []Ref{{KindTable, "c"}}},
		{Kind: KindTable, Name: "c", Deps: []Ref{{KindSequence, "c_seq"}, {KindTable, "other_schema"}}},
		{Kind: KindSequence, Name: "c_seq"},
	}
	sorted, err := SortObjects(objs)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range sorted {
		names = append(names, o.Name)
	}
	exp := []string{"c_seq", "b", "c", "z_seq", "a"}
	if d := cmp.Diff(exp, names); d != "" {
		t.Error(d)
	}

	// circular
	objs = []*Object{
		{Kind: KindTable, Name: "a", Deps: []Ref{{KindTable, "b"}}},
		{Kind: KindTable, Name: "b", Deps: []Ref{{KindTable, "a"}}},
		{Kind: KindTable, Name: "c"},
	}
	_, err = SortObjects(objs)
	if err == nil || !strings.Contains(err.Error(), `table "a", table "b"`) {
		t.Errorf("circular dependency error wanted: %v", err)
	}
}

func TestDump(t *testing.T) {
	rows := make([]Row, 12)
	for i := range rows {
		rows[i] = Row{string(rune('a' + i)), "NULL"}
	}
	ss := &Snapshot{
		Objects: []*Object{
			{Kind: KindTrigger, Name: "trg", Stmts: []string{"CREATE TRIGGER trg"}},
			{Kind: KindSequence, Name: "seq", Stmts: []string{"CREATE SEQUENCE seq", "SELECT setval('seq', 3)"}},
			table("t", "CREATE TABLE t (a int, b int)"),
			table("empty", "CREATE TABLE empty (a int)"),
			{
				Kind: KindProcedure, Name: "p", Stmts: []string{"CREATE PROCEDURE p() BEGIN SELECT 1; END"},
				Term: "//", Before: "DELIMITER //\n", After: "\nDELIMITER ;",
			},
		},
		Records: map[string]*Records{
			"t":     {Columns: []string{"a", "b"}, Rows: rows, Insert: "INSERT INTO t (a, b) VALUES"},
			"empty": {Columns: []string{"a"}, Insert: "INSERT INTO empty (a) VALUES"},
		},
	}

	exp := `CREATE SEQUENCE seq;
SELECT setval('seq', 3);

CREATE TABLE t (a int, b int);

INSERT INTO t (a, b) VALUES
  (a, NULL),
  (b, NULL),
  (c, NULL),
  (d, NULL),
  (e, NULL),
  (f, NULL),
  (g, NULL),
  (h, NULL),
  (i, NULL),
  (j, NULL);

INSERT INTO t (a, b) VALUES
  (k, NULL),
  (l, NULL);

CREATE TABLE empty (a int);

DELIMITER //
CREATE PROCEDURE p() BEGIN SELECT 1; END//
DELIMITER ;

CREATE TRIGGER trg;

`
	var b strings.Builder
	if err := Dump(&b, ss); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(exp, b.String()); d != "" {
		t.Error(d)
	}
}
