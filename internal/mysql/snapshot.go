// Package mysql is the MySQL dialect.
package mysql

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/makiuchi-d/migsql/dbstate"
	"github.com/makiuchi-d/migsql/internal/dbutil"
)

type Querier = dbutil.Querier

// quoteIdent quotes an identifier with backquotes.
func quoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// quoteString quotes a string as a MySQL string literal.
func quoteString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for _, c := range s {
		switch c {
		case 0:
			b.WriteString(`\0`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case 26: // ^Z
			b.WriteString(`\Z`)
		case '\'':
			b.WriteString(`\'`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// HasMigrationTable reports whether the current database has the
// '_migrations' table.
func HasMigrationTable(ctx context.Context, q Querier) (bool, error) {
	const query = `SELECT COUNT(*) FROM information_schema.tables
 WHERE table_schema = DATABASE() AND table_name = '_migrations'`
	var n int
	if err := dbutil.Row(ctx, q, query, nil, &n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// TakeSnapshot reads the tables, their records and the stored procedures.
func TakeSnapshot(ctx context.Context, q Querier) (*dbstate.Snapshot, error) {
	ss := &dbstate.Snapshot{
		Records: make(map[string]*dbstate.Records),
	}

	tbls, err := getTables(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, t := range tbls {
		ss.Objects = append(ss.Objects, t.obj)
		rec, err := getRecords(ctx, q, t)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", t.obj.Name, err)
		}
		ss.Records[t.obj.Name] = rec
	}

	procs, err := getProcedures(ctx, q)
	if err != nil {
		return nil, err
	}
	// The tables a procedure uses are not known without parsing its body,
	// but go-mysql-server requires them on CREATE PROCEDURE.
	// So procedures are created after all tables.
	for _, p := range procs {
		for _, t := range tbls {
			p.Deps = append(p.Deps, t.obj.Ref())
		}
	}
	ss.Objects = append(ss.Objects, procs...)

	ss.Objects, err = dbstate.SortObjects(ss.Objects)
	if err != nil {
		return nil, err
	}
	return ss, nil
}

type table struct {
	obj       *dbstate.Object
	generated []string // generated columns
}

var (
	reRef           = regexp.MustCompile("REFERENCES `((?:[^`]|``)+)`")
	reAutoIncrement = regexp.MustCompile(` AUTO_INCREMENT=([0-9]+)`)
	reGenerated     = regexp.MustCompile("(?m)^\\s*`((?:[^`]|``)+)` .* GENERATED ALWAYS AS ")
)

func unquoteIdent(s string) string {
	return strings.ReplaceAll(s, "``", "`")
}

func getTables(ctx context.Context, q Querier) ([]*table, error) {
	const query = `SELECT table_name FROM information_schema.tables
 WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE'
 ORDER BY table_name`
	names, err := dbutil.Strings(ctx, q, query)
	if err != nil {
		return nil, err
	}

	tbls := make([]*table, 0, len(names))
	for _, n := range names {
		var tbl, create string
		if err := dbutil.Row(ctx, q, "SHOW CREATE TABLE "+quoteIdent(n), nil, &tbl, &create); err != nil {
			return nil, err
		}
		tbls = append(tbls, buildTable(n, create))
	}
	return tbls, nil
}

// buildTable makes a table object from the text of SHOW CREATE TABLE.
// The AUTO_INCREMENT counter is taken out of the CREATE TABLE as an
// independent statement, so that a change of the counter is not mixed up with
// a change of the definition.
func buildTable(name, create string) *table {
	stmts := []string{create}

	// table options are in the last line
	if i := strings.LastIndexByte(create, '\n'); i >= 0 {
		opts := create[i:]
		if m := reAutoIncrement.FindStringSubmatchIndex(opts); m != nil {
			stmts[0] = create[:i] + opts[:m[0]] + opts[m[1]:]
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s AUTO_INCREMENT = %s",
				quoteIdent(name), opts[m[2]:m[3]]))
		}
	}

	t := &table{
		obj: &dbstate.Object{
			Kind:  dbstate.KindTable,
			Name:  name,
			Stmts: stmts,
		},
	}
	for _, m := range reRef.FindAllStringSubmatch(create, -1) {
		ref := dbstate.Ref{Kind: dbstate.KindTable, Name: unquoteIdent(m[1])}
		if ref.Name != name && !slices.Contains(t.obj.Deps, ref) {
			t.obj.Deps = append(t.obj.Deps, ref)
		}
	}
	for _, m := range reGenerated.FindAllStringSubmatch(create, -1) {
		t.generated = append(t.generated, unquoteIdent(m[1]))
	}
	return t
}

// knownProcedures are the procedures read even if the catalog does not list them.
// go-mysql-server does not have a catalog of the stored procedures
// (information_schema.routines is empty).
var knownProcedures = []string{"_migration_exists"}

func getProcedures(ctx context.Context, q Querier) ([]*dbstate.Object, error) {
	const query = `SELECT routine_name FROM information_schema.routines
 WHERE routine_schema = DATABASE() AND routine_type = 'PROCEDURE'`
	names, err := dbutil.Strings(ctx, q, query)
	if err != nil {
		return nil, err
	}
	listed := len(names)
	for _, n := range knownProcedures {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}

	objs := make([]*dbstate.Object, 0, len(names))
	for i, n := range names {
		create, err := showCreateProcedure(ctx, q, n)
		if err != nil {
			if i >= listed {
				// a known procedure which does not exist
				continue
			}
			return nil, err
		}
		objs = append(objs, &dbstate.Object{
			Kind:   dbstate.KindProcedure,
			Name:   n,
			Stmts:  []string{create},
			Term:   "//",
			Before: "DELIMITER //\n",
			After:  "\nDELIMITER ;",
		})
	}
	return objs, nil
}

func showCreateProcedure(ctx context.Context, q Querier, name string) (string, error) {
	var create string
	found := false
	err := dbutil.Each(ctx, q, "SHOW CREATE PROCEDURE "+quoteIdent(name), nil, func(rows *sql.Rows) error {
		v, err := dbutil.Named(rows, "Create Procedure")
		if err != nil {
			return err
		}
		create, found = v[0].String, true
		return nil
	})
	if err == nil && !found {
		err = sql.ErrNoRows
	}
	return create, err
}

type column struct {
	Name     string
	DataType string
}

// literal forms by the data type
const (
	formString = iota
	formNumber
	formBinary
)

func literalForm(dataType string) int {
	switch strings.ToLower(dataType) {
	case "tinyint", "smallint", "mediumint", "int", "integer", "bigint",
		"decimal", "numeric", "float", "double", "real", "year":
		return formNumber
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob", "bit":
		return formBinary
	}
	return formString
}

// getRecords reads all records of the table as SQL literals.
//
// The values are converted to text by the server (CAST AS CHAR, HEX), and only
// the form of the literal is decided by the data type of the column.
// Rows are ordered by the primary key, or by all values without it.
func getRecords(ctx context.Context, q Querier, t *table) (*dbstate.Records, error) {
	name := t.obj.Name

	const qcols = `SELECT column_name AS name, data_type AS data_type FROM information_schema.columns
 WHERE table_schema = DATABASE() AND table_name = ?
 ORDER BY ordinal_position`
	var allcols []column
	err := dbutil.Each(ctx, q, qcols, []any{name}, func(rows *sql.Rows) error {
		var c column
		if err := rows.Scan(&c.Name, &c.DataType); err != nil {
			return err
		}
		allcols = append(allcols, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var cols []column
	for _, c := range allcols {
		if !slices.Contains(t.generated, c.Name) {
			cols = append(cols, c)
		}
	}

	rec := &dbstate.Records{
		Columns: make([]string, len(cols)),
	}
	qnames := make([]string, len(cols))
	exprs := make([]string, len(cols))
	forms := make([]int, len(cols))
	for i, c := range cols {
		rec.Columns[i] = c.Name
		qnames[i] = quoteIdent(c.Name)
		forms[i] = literalForm(c.DataType)
		if forms[i] == formBinary {
			exprs[i] = "HEX(" + qnames[i] + ")"
		} else {
			exprs[i] = "CAST(" + qnames[i] + " AS CHAR)"
		}
	}
	rec.Insert = fmt.Sprintf("INSERT INTO %s (%s) VALUES",
		quoteIdent(name), strings.Join(qnames, ", "))
	if len(cols) == 0 {
		return rec, nil
	}

	pk, err := primaryKey(ctx, q, name)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf("SELECT %s FROM %s", strings.Join(exprs, ", "), quoteIdent(name))
	if len(pk) > 0 {
		query += " ORDER BY " + strings.Join(pk, ", ")
	}

	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	err = dbutil.Each(ctx, q, query, nil, func(rows *sql.Rows) error {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		row := make(dbstate.Row, len(cols))
		for i, v := range vals {
			row[i] = literal(forms[i], v)
		}
		rec.Rows = append(rec.Rows, row)
		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(pk) == 0 {
		slices.SortFunc(rec.Rows, func(a, b dbstate.Row) int { return slices.Compare(a, b) })
	}
	return rec, nil
}

func literal(form int, v sql.NullString) string {
	if !v.Valid {
		return "NULL"
	}
	switch form {
	case formNumber:
		return v.String
	case formBinary:
		h := v.String
		if len(h)%2 != 0 {
			h = "0" + h
		}
		return "X'" + h + "'"
	}
	return quoteString(v.String)
}

type keyColumn struct {
	Column string
	Seq    int
}

func primaryKey(ctx context.Context, q Querier, table string) ([]string, error) {
	var keys []keyColumn
	query := "SHOW KEYS FROM " + quoteIdent(table) + " WHERE Key_name = 'PRIMARY'"
	err := dbutil.Each(ctx, q, query, nil, func(rows *sql.Rows) error {
		v, err := dbutil.Named(rows, "Column_name", "Seq_in_index")
		if err != nil {
			return err
		}
		seq, err := strconv.Atoi(v[1].String)
		if err != nil {
			return fmt.Errorf("Seq_in_index: %w", err)
		}
		keys = append(keys, keyColumn{Column: v[0].String, Seq: seq})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(keys, func(a, b keyColumn) int { return cmp.Compare(a.Seq, b.Seq) })
	pk := make([]string, len(keys))
	for i, k := range keys {
		pk[i] = quoteIdent(k.Column)
	}
	return pk, nil
}
