package migsqltest

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/makiuchi-d/migsql/dbstate"
)

func table(name string, stmts ...string) *dbstate.Object {
	return &dbstate.Object{Kind: dbstate.KindTable, Name: name, Stmts: stmts}
}

func TestDiff(t *testing.T) {
	base := func() *dbstate.Snapshot {
		return &dbstate.Snapshot{
			Objects: []*dbstate.Object{
				{Kind: dbstate.KindSequence, Name: "s", Stmts: []string{"CREATE SEQUENCE s", "SELECT setval('s', 1)"}},
				table("t1", "CREATE TABLE t1 (\n  a int,\n  b int,\n  c int,\n  d int,\n  e int,\n  f int\n)"),
				table("t2", "CREATE TABLE t2 (id int, v text)"),
			},
			Records: map[string]*dbstate.Records{
				"t1": {Columns: []string{"a", "b", "c", "d", "e", "f"}},
				"t2": {Columns: []string{"id", "v"}, Rows: []dbstate.Row{{"1", "'a'"}, {"2", "'b'"}, {"3", "'c'"}}},
			},
		}
	}

	tests := map[string]struct {
		modify func(ss *dbstate.Snapshot)
		opt    DiffOptions
		exp    string
	}{
		"same": {
			modify: func(ss *dbstate.Snapshot) {},
		},
		"order is not compared": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Objects[0], ss.Objects[2] = ss.Objects[2], ss.Objects[0]
				ss.Objects[1].Deps = []dbstate.Ref{{Kind: dbstate.KindSequence, Name: "s"}}
				ss.Objects[1].Term = "//"
			},
		},
		"unexpected": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Objects = append(ss.Objects, &dbstate.Object{Kind: dbstate.KindView, Name: "v"})
			},
			exp: "unexpected view \"v\" found\n",
		},
		"missing": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Objects = ss.Objects[1:]
			},
			exp: "missing sequence \"s\"\n",
		},
		"same name, different kind": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Objects[0].Kind = dbstate.KindTable
			},
			exp: "unexpected table \"s\" found\nmissing sequence \"s\"\n",
		},
		"stmts differ": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Objects[1].Stmts[0] = strings.Replace(ss.Objects[1].Stmts[0], "f int", "f text", 1)
				ss.Objects[1].Stmts = append(ss.Objects[1].Stmts, "ALTER TABLE t1 AUTO_INCREMENT = 2")
				// records are not compared when the definition differs
				ss.Records["t1"].Rows = []dbstate.Row{{"1", "2", "3", "4", "5", "6"}}
			},
			exp: "" +
				"table \"t1\" differs:\n" +
				"...\n" +
				"   e int,\n" +
				"-  f int\n" +
				"+  f text\n" +
				" )\n" +
				"+ALTER TABLE t1 AUTO_INCREMENT = 2\n",
		},
		"records differ": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Records["t2"].Rows[1] = dbstate.Row{"2", "'B'"}
			},
			exp: "" +
				"records in \"t2\" differs:\n" +
				" (1, 'a')\n" +
				"-(2, 'b')\n" +
				"+(2, 'B')\n" +
				" (3, 'c')\n",
		},
		"ignored column": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Records["t2"].Rows[1] = dbstate.Row{"2", "'B'"}
			},
			opt: DiffOptions{Ignores: map[string][]string{"t2": {"v"}}},
		},
		"ignored table": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Records["t2"].Rows = nil
			},
			opt: DiffOptions{Ignores: map[string][]string{"t2": {"*"}}},
		},
		"ignore is exact match": {
			modify: func(ss *dbstate.Snapshot) {
				ss.Records["t2"].Rows[1] = dbstate.Row{"2", "'B'"}
			},
			opt: DiffOptions{Ignores: map[string][]string{"t2": {"V"}, "T2": {"v"}}},
			exp: "" +
				"records in \"t2\" differs:\n" +
				" (1, 'a')\n" +
				"-(2, 'b')\n" +
				"+(2, 'B')\n" +
				" (3, 'c')\n",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			after := base()
			test.modify(after)
			diff := Diff(base(), after, test.opt)
			if d := cmp.Diff(test.exp, diff); d != "" {
				t.Error(d)
			}
		})
	}
}
