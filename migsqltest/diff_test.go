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
	base := func() *dbstate.State {
		return &dbstate.State{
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
		modify func(st *dbstate.State)
		opt    DiffOptions
		exp    string
	}{
		"same": {
			modify: func(st *dbstate.State) {},
		},
		"order is not compared": {
			modify: func(st *dbstate.State) {
				st.Objects[0], st.Objects[2] = st.Objects[2], st.Objects[0]
				st.Objects[1].Deps = []dbstate.Ref{{Kind: dbstate.KindSequence, Name: "s"}}
				st.Objects[1].Term = "//"
			},
		},
		"unexpected": {
			modify: func(st *dbstate.State) {
				st.Objects = append(st.Objects, &dbstate.Object{Kind: dbstate.KindView, Name: "v"})
			},
			exp: "unexpected view \"v\" found",
		},
		"missing": {
			modify: func(st *dbstate.State) {
				st.Objects = st.Objects[1:]
			},
			exp: "missing sequence \"s\"",
		},
		"same name, different kind": {
			modify: func(st *dbstate.State) {
				st.Objects[0].Kind = dbstate.KindTable
			},
			exp: "unexpected table \"s\" found\nmissing sequence \"s\"",
		},
		"stmts differ": {
			modify: func(st *dbstate.State) {
				st.Objects[1].Stmts[0] = strings.Replace(st.Objects[1].Stmts[0], "f int", "f text", 1)
				st.Objects[1].Stmts = append(st.Objects[1].Stmts, "ALTER TABLE t1 AUTO_INCREMENT = 2")
				// records are not compared when the definition differs
				st.Records["t1"].Rows = []dbstate.Row{{"1", "2", "3", "4", "5", "6"}}
			},
			exp: "" +
				"table \"t1\" differs:\n" +
				"...\n" +
				"   e int,\n" +
				"-  f int\n" +
				"+  f text\n" +
				" )\n" +
				"+ALTER TABLE t1 AUTO_INCREMENT = 2",
		},
		"records differ": {
			modify: func(st *dbstate.State) {
				st.Records["t2"].Rows[1] = dbstate.Row{"2", "'B'"}
			},
			exp: "" +
				"records in \"t2\" differs:\n" +
				" (1, 'a')\n" +
				"-(2, 'b')\n" +
				"+(2, 'B')\n" +
				" (3, 'c')",
		},
		"ignored column": {
			modify: func(st *dbstate.State) {
				st.Records["t2"].Rows[1] = dbstate.Row{"2", "'B'"}
			},
			opt: DiffOptions{Ignores: map[string][]string{"t2": {"v"}}},
		},
		"ignored table": {
			modify: func(st *dbstate.State) {
				st.Records["t2"].Rows = nil
			},
			opt: DiffOptions{Ignores: map[string][]string{"t2": {"*"}}},
		},
		"ignore is exact match": {
			modify: func(st *dbstate.State) {
				st.Records["t2"].Rows[1] = dbstate.Row{"2", "'B'"}
			},
			opt: DiffOptions{Ignores: map[string][]string{"t2": {"V"}, "T2": {"v"}}},
			exp: "" +
				"records in \"t2\" differs:\n" +
				" (1, 'a')\n" +
				"-(2, 'b')\n" +
				"+(2, 'B')\n" +
				" (3, 'c')",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			after := base()
			test.modify(after)
			diff := Diff(base(), after, test.opt)
			if d := cmp.Diff(test.exp, diff.String()); d != "" {
				t.Error(d)
			}
		})
	}
}

func TestDiffTypes(t *testing.T) {
	before := &dbstate.State{
		Objects: []*dbstate.Object{table("t1", "CREATE TABLE t1 (a int)"), table("t2", "CREATE TABLE t2 (a int)"), table("t3", "CREATE TABLE t3 (a int)")},
		Records: map[string]*dbstate.Records{"t2": {Columns: []string{"a"}, Rows: []dbstate.Row{{"1"}}}},
	}
	after := &dbstate.State{
		Objects: []*dbstate.Object{table("t1", "CREATE TABLE t1 (a text)"), table("t2", "CREATE TABLE t2 (a int)"), table("t4", "CREATE TABLE t4 (a int)")},
		Records: map[string]*dbstate.Records{"t2": {Columns: []string{"a"}, Rows: []dbstate.Row{{"2"}}}},
	}
	ref := func(name string) dbstate.Ref { return dbstate.Ref{Kind: dbstate.KindTable, Name: name} }
	exp := Differences{
		{Type: DiffChanged, Ref: ref("t1"), Text: "-CREATE TABLE t1 (a int)\n+CREATE TABLE t1 (a text)"},
		{Type: DiffRecordsChanged, Ref: ref("t2"), Text: "-(1)\n+(2)"},
		{Type: DiffUnexpected, Ref: ref("t4")},
		{Type: DiffMissing, Ref: ref("t3")},
	}
	if d := cmp.Diff(exp, Diff(before, after, DiffOptions{})); d != "" {
		t.Error(d)
	}
}
