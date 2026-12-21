// Package pg is the PostgreSQL dialect.
package pg

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/makiuchi-d/migsql/dbstate"
	"github.com/makiuchi-d/migsql/internal/dbutil"
)

type Querier = dbutil.Querier

// quoteIdent quotes an identifier as PostgreSQL does.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// quoteLiteral quotes a string as PostgreSQL does (standard_conforming_strings = on).
func quoteLiteral(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `''`) + `'`
}

const qHasMigrationTable = `
SELECT EXISTS (
  SELECT 1 FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE n.nspname = current_schema() AND c.relname = '_migrations' AND c.relkind = 'r')`

// HasMigrationTable reports whether the current schema has the
// '_migrations' table.
func HasMigrationTable(ctx context.Context, q Querier) (bool, error) {
	var ok bool
	if err := dbutil.Row(ctx, q, qHasMigrationTable, nil, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

// TakeSnapshot reads the tables, their records, the sequences and the
// stored procedures of the current schema.
func TakeSnapshot(ctx context.Context, q Querier) (*dbstate.Snapshot, error) {
	seqs, err := getSequences(ctx, q)
	if err != nil {
		return nil, err
	}
	tbls, err := getTables(ctx, q, seqs)
	if err != nil {
		return nil, err
	}

	ss := &dbstate.Snapshot{
		Records: make(map[string]*dbstate.Records, len(tbls)),
	}
	for _, s := range seqs {
		ss.Objects = append(ss.Objects, s.object())
	}
	for _, t := range tbls {
		ss.Objects = append(ss.Objects, t)
		rec, err := getRecords(ctx, q, t.Name)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", t.Name, err)
		}
		ss.Records[t.Name] = rec
	}

	procs, err := getProcedures(ctx, q)
	if err != nil {
		return nil, err
	}
	// The tables a procedure uses are not known without parsing its body,
	// and a procedure in SQL language requires them on CREATE PROCEDURE.
	// So procedures are created after all tables.
	for _, p := range procs {
		for _, t := range tbls {
			p.Deps = append(p.Deps, t.Ref())
		}
	}
	ss.Objects = append(ss.Objects, procs...)

	ss.Objects, err = dbstate.SortObjects(ss.Objects)
	if err != nil {
		return nil, err
	}
	return ss, nil
}

// ---- sequences

// sequence is a sequence with its current counter.
// An identity sequence is created by the column definition, so only its
// counter is restored, after the table.
type sequence struct {
	Name        string
	Type        string
	Start       int64
	Increment   int64
	Min         int64
	Max         int64
	Cache       int64
	Cycle       bool
	Identity    bool
	OwnerTable  sql.NullString
	OwnerColumn sql.NullString
	Last        int64
	IsCalled    bool
}

func (s *sequence) create() string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE SEQUENCE %s AS %s", quoteIdent(s.Name), s.Type)
	fmt.Fprintf(&b, " START WITH %d INCREMENT BY %d", s.Start, s.Increment)
	fmt.Fprintf(&b, " MINVALUE %d MAXVALUE %d CACHE %d", s.Min, s.Max, s.Cache)
	if s.Cycle {
		b.WriteString(" CYCLE")
	}
	return b.String()
}

// ownedBy returns the statement that ties the sequence to its column.
func (s *sequence) ownedBy() string {
	return fmt.Sprintf("ALTER SEQUENCE %s OWNED BY %s.%s",
		quoteIdent(s.Name), quoteIdent(s.OwnerTable.String), quoteIdent(s.OwnerColumn.String))
}

// setVal returns the statement that restores the counter.
func (s *sequence) setVal() string {
	return fmt.Sprintf("SELECT setval(%s, %d, %v)",
		quoteLiteral(quoteIdent(s.Name)), s.Last, s.IsCalled)
}

func (s *sequence) object() *dbstate.Object {
	o := &dbstate.Object{
		Kind: dbstate.KindSequence,
		Name: s.Name,
	}
	if s.Identity {
		o.Stmts = []string{s.setVal()}
		o.Deps = []dbstate.Ref{{Kind: dbstate.KindTable, Name: s.OwnerTable.String}}
	} else {
		o.Stmts = []string{s.create(), s.setVal()}
	}
	return o
}

const qSequences = `
SELECT c.relname AS name,
       format_type(s.seqtypid, NULL) AS type,
       s.seqstart AS start, s.seqincrement AS increment,
       s.seqmin AS min, s.seqmax AS max, s.seqcache AS cache, s.seqcycle AS cycle,
       coalesce(a.attidentity, '') <> '' AS identity,
       tc.relname AS owner_table,
       a.attname AS owner_column
  FROM pg_sequence s
  JOIN pg_class c ON c.oid = s.seqrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_depend d ON d.classid = 'pg_class'::regclass AND d.objid = c.oid
                       AND d.refclassid = 'pg_class'::regclass AND d.deptype IN ('a', 'i')
  LEFT JOIN pg_class tc ON tc.oid = d.refobjid
                       AND tc.relkind = 'r' AND tc.relpersistence = 'p'
  LEFT JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
 WHERE n.nspname = current_schema()
 ORDER BY c.relname`

// getSequences returns every sequence of the schema with its current counter.
// The counter is read from the sequence itself: deriving it from the table
// data would lose a counter set by setval or advanced past the rows.
func getSequences(ctx context.Context, q Querier) ([]*sequence, error) {
	var seqs []*sequence
	err := dbutil.Each(ctx, q, qSequences, nil, func(rows *sql.Rows) error {
		s := &sequence{}
		err := rows.Scan(&s.Name, &s.Type, &s.Start, &s.Increment, &s.Min, &s.Max, &s.Cache,
			&s.Cycle, &s.Identity, &s.OwnerTable, &s.OwnerColumn)
		if err != nil {
			return err
		}
		seqs = append(seqs, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, s := range seqs {
		query := fmt.Sprintf("SELECT last_value, is_called FROM %s", quoteIdent(s.Name))
		if err := dbutil.Row(ctx, q, query, nil, &s.Last, &s.IsCalled); err != nil {
			return nil, err
		}
	}
	return seqs, nil
}

// ---- tables

type column struct {
	Table     string
	Name      string
	Type      string
	NotNull   bool
	Identity  string // "" | "a" (always) | "d" (by default)
	Generated bool
	Default   sql.NullString
}

// def returns the column definition in a CREATE TABLE statement.
func (c *column) def() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", quoteIdent(c.Name), c.Type)
	switch c.Identity {
	case "a":
		b.WriteString(" GENERATED ALWAYS AS IDENTITY")
	case "d":
		b.WriteString(" GENERATED BY DEFAULT AS IDENTITY")
	}
	if c.Default.Valid {
		if c.Generated {
			fmt.Fprintf(&b, " GENERATED ALWAYS AS (%s) STORED", c.Default.String)
		} else {
			fmt.Fprintf(&b, " DEFAULT %s", c.Default.String)
		}
	}
	if c.NotNull {
		b.WriteString(" NOT NULL")
	}
	return b.String()
}

type constraint struct {
	Table    string
	Name     string
	Def      string
	RefTable sql.NullString
}

const qTables = `
SELECT c.relname
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = current_schema() AND c.relkind = 'r' AND c.relpersistence = 'p'
 ORDER BY c.relname`

const qColumns = `
SELECT c.relname AS "table",
       a.attname AS name,
       format_type(a.atttypid, a.atttypmod) AS type,
       a.attnotnull AS not_null,
       a.attidentity AS identity,
       a.attgenerated <> '' AS generated,
       pg_get_expr(ad.adbin, ad.adrelid) AS default_expr
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_attribute a ON a.attrelid = c.oid
  LEFT JOIN pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
 WHERE n.nspname = current_schema() AND c.relkind = 'r' AND c.relpersistence = 'p'
   AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY c.relname, a.attnum`

const qConstraints = `
SELECT c.relname AS "table",
       con.conname AS name,
       pg_get_constraintdef(con.oid) AS def,
       fc.relname AS ref_table
  FROM pg_constraint con
  JOIN pg_class c ON c.oid = con.conrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_class fc ON fc.oid = con.confrelid
 WHERE n.nspname = current_schema() AND con.contype IN ('p', 'u', 'f', 'c', 'x')
 ORDER BY c.relname, con.contype, con.conname`

const qIndexes = `
SELECT c.relname AS "table",
       pg_get_indexdef(i.indexrelid) AS def
  FROM pg_index i
  JOIN pg_class ic ON ic.oid = i.indexrelid
  JOIN pg_class c ON c.oid = i.indrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = current_schema() AND c.relkind = 'r' AND c.relpersistence = 'p'
   AND NOT EXISTS (SELECT 1 FROM pg_constraint con WHERE con.conindid = i.indexrelid)
 ORDER BY c.relname, ic.relname`

// sequences used by the column defaults (nextval)
const qSequenceUses = `
SELECT DISTINCT c.relname AS "table", sc.relname AS "sequence"
  FROM pg_attrdef ad
  JOIN pg_class c ON c.oid = ad.adrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_depend d ON d.classid = 'pg_attrdef'::regclass AND d.objid = ad.oid
                  AND d.refclassid = 'pg_class'::regclass
  JOIN pg_class sc ON sc.oid = d.refobjid AND sc.relkind = 'S'
 WHERE n.nspname = current_schema()
 ORDER BY 1, 2`

// getTables reconstructs the tables from the system catalogs.
// PostgreSQL has no "SHOW CREATE TABLE". The statements of a table are the
// CREATE TABLE, the ownership of its serial sequences and the indexes not
// backed by a constraint.
func getTables(ctx context.Context, q Querier, seqs []*sequence) ([]*dbstate.Object, error) {
	names, err := dbutil.Strings(ctx, q, qTables)
	if err != nil {
		return nil, err
	}
	tblmap := make(map[string]*dbstate.Object, len(names))
	for _, n := range names {
		tblmap[n] = &dbstate.Object{Kind: dbstate.KindTable, Name: n}
	}
	addDep := func(t *dbstate.Object, ref dbstate.Ref) {
		if ref != t.Ref() && !slices.Contains(t.Deps, ref) {
			t.Deps = append(t.Deps, ref)
		}
	}

	colmap := make(map[string][]*column, len(names))
	err = dbutil.Each(ctx, q, qColumns, nil, func(rows *sql.Rows) error {
		c := &column{}
		if err := rows.Scan(&c.Table, &c.Name, &c.Type, &c.NotNull, &c.Identity, &c.Generated, &c.Default); err != nil {
			return err
		}
		colmap[c.Table] = append(colmap[c.Table], c)
		return nil
	})
	if err != nil {
		return nil, err
	}

	conmap := make(map[string][]*constraint, len(names))
	err = dbutil.Each(ctx, q, qConstraints, nil, func(rows *sql.Rows) error {
		c := &constraint{}
		if err := rows.Scan(&c.Table, &c.Name, &c.Def, &c.RefTable); err != nil {
			return err
		}
		t, ok := tblmap[c.Table]
		if !ok {
			return nil
		}
		conmap[c.Table] = append(conmap[c.Table], c)
		if c.RefTable.Valid {
			addDep(t, dbstate.Ref{Kind: dbstate.KindTable, Name: c.RefTable.String})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	idxmap := make(map[string][]string, len(names))
	err = dbutil.Each(ctx, q, qIndexes, nil, func(rows *sql.Rows) error {
		var table, def string
		if err := rows.Scan(&table, &def); err != nil {
			return err
		}
		idxmap[table] = append(idxmap[table], def)
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = dbutil.Each(ctx, q, qSequenceUses, nil, func(rows *sql.Rows) error {
		var table, seq string
		if err := rows.Scan(&table, &seq); err != nil {
			return err
		}
		if t, ok := tblmap[table]; ok {
			addDep(t, dbstate.Ref{Kind: dbstate.KindSequence, Name: seq})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	owned := make(map[string][]*sequence, len(names))
	for _, s := range seqs {
		if !s.Identity && s.OwnerTable.Valid && s.OwnerColumn.Valid {
			owned[s.OwnerTable.String] = append(owned[s.OwnerTable.String], s)
			if t, ok := tblmap[s.OwnerTable.String]; ok {
				addDep(t, dbstate.Ref{Kind: dbstate.KindSequence, Name: s.Name})
			}
		}
	}

	tbls := make([]*dbstate.Object, 0, len(names))
	for _, n := range names {
		t := tblmap[n]
		t.Stmts = append(t.Stmts, createTable(n, colmap[n], conmap[n]))
		for _, s := range owned[n] {
			t.Stmts = append(t.Stmts, s.ownedBy())
		}
		t.Stmts = append(t.Stmts, idxmap[n]...)
		tbls = append(tbls, t)
	}
	return tbls, nil
}

func createTable(name string, cols []*column, cons []*constraint) string {
	defs := make([]string, 0, len(cols)+len(cons))
	for _, c := range cols {
		defs = append(defs, "    "+c.def())
	}
	for _, c := range cons {
		defs = append(defs, fmt.Sprintf("    CONSTRAINT %s %s", quoteIdent(c.Name), c.Def))
	}
	return fmt.Sprintf("CREATE TABLE %s (\n%s\n)", quoteIdent(name), strings.Join(defs, ",\n"))
}

// ---- records

type recordColumn struct {
	Name     string
	Always   bool
	Category string
	Bytea    bool
}

// A generated column cannot be given a value, so it is left out.
const qRecordColumns = `
SELECT a.attname AS name,
       a.attidentity = 'a' AS always,
       t.typcategory AS category,
       t.typname = 'bytea' AS bytea
  FROM pg_attribute a
  JOIN pg_type t ON t.oid = a.atttypid
 WHERE a.attrelid = to_regclass($1) AND a.attnum > 0 AND NOT a.attisdropped
   AND a.attgenerated = ''
 ORDER BY a.attnum`

const qPrimaryKey = `
SELECT a.attname
  FROM pg_index i
  JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
 WHERE i.indrelid = to_regclass($1) AND i.indisprimary
 ORDER BY array_position(i.indkey::int2[], a.attnum)`

// literal forms by the type category
const (
	formQuoted = iota // already quoted by quote_nullable()
	formNumber
	formBytea
)

var reNumber = regexp.MustCompile(`^-?[0-9]`)

// getRecords reads all records of the table as SQL literals.
//
// The values are converted to text by the server, and only the form of the
// literal is decided by the type: numbers are bare, bytea is a hex literal,
// and the others are quoted by quote_nullable(), which applies the output
// function of the type (json, arrays and the like).
//
// Rows are ordered by the primary key, or by all values without it.
// The heap order of PostgreSQL is not stable (an UPDATE moves the row).
func getRecords(ctx context.Context, q Querier, table string) (*dbstate.Records, error) {
	name := quoteIdent(table)

	var cols []recordColumn
	err := dbutil.Each(ctx, q, qRecordColumns, []any{name}, func(rows *sql.Rows) error {
		var c recordColumn
		if err := rows.Scan(&c.Name, &c.Always, &c.Category, &c.Bytea); err != nil {
			return err
		}
		cols = append(cols, c)
		return nil
	})
	if err != nil {
		return nil, err
	}

	rec := &dbstate.Records{
		Columns: make([]string, len(cols)),
	}
	qnames := make([]string, len(cols))
	exprs := make([]string, len(cols))
	forms := make([]int, len(cols))
	option := ""
	for i, c := range cols {
		rec.Columns[i] = c.Name
		qnames[i] = quoteIdent(c.Name)
		switch {
		case c.Bytea:
			forms[i] = formBytea
			exprs[i] = "encode(" + qnames[i] + ", 'hex')"
		case c.Category == "N":
			forms[i] = formNumber
			exprs[i] = qnames[i] + "::text"
		default:
			forms[i] = formQuoted
			exprs[i] = "quote_nullable(" + qnames[i] + ")"
		}
		if c.Always {
			option = "OVERRIDING SYSTEM VALUE "
		}
	}
	rec.Insert = fmt.Sprintf("INSERT INTO %s (%s) %sVALUES", name, strings.Join(qnames, ", "), option)
	if len(cols) == 0 {
		return rec, nil
	}

	pk, err := dbutil.Strings(ctx, q, qPrimaryKey, name)
	if err != nil {
		return nil, err
	}
	for i := range pk {
		pk[i] = quoteIdent(pk[i])
	}

	query := fmt.Sprintf("SELECT %s FROM %s", strings.Join(exprs, ", "), name)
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
		if !reNumber.MatchString(v.String) {
			return quoteLiteral(v.String) // NaN, Infinity, money
		}
	case formBytea:
		return `'\x` + v.String + `'`
	}
	return v.String
}

// ---- procedures

// qProcedures lists the procedures in the current schema, except the ones
// of extensions.
const qProcedures = `
SELECT p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ')',
       n.nspname,
       pg_get_functiondef(p.oid)
  FROM pg_proc p
  JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname = current_schema() AND p.prokind = 'p'
   AND NOT EXISTS (SELECT 1 FROM pg_depend d
                    WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
 ORDER BY 1`

func getProcedures(ctx context.Context, q Querier) ([]*dbstate.Object, error) {
	var objs []*dbstate.Object
	err := dbutil.Each(ctx, q, qProcedures, nil, func(rows *sql.Rows) error {
		var name, schema, def string
		if err := rows.Scan(&name, &schema, &def); err != nil {
			return err
		}
		objs = append(objs, &dbstate.Object{
			Kind:  dbstate.KindProcedure,
			Name:  name,
			Stmts: []string{unqualify(strings.TrimSpace(def), schema)},
		})
		return nil
	})
	return objs, err
}

// unqualify removes the schema name that pg_get_functiondef always puts
// before the procedure name, as the tables are written without it.
func unqualify(def, schema string) string {
	const head = "CREATE OR REPLACE PROCEDURE "
	if rest, ok := strings.CutPrefix(def, head+quoteIdent(schema)+"."); ok {
		return head + rest
	}
	if rest, ok := strings.CutPrefix(def, head+schema+"."); ok {
		return head + rest
	}
	return def
}
