package migsqltest

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/makiuchi-d/anydiff"

	"github.com/makiuchi-d/migsql/dbstate"
)

// DiffOptions controls Diff.
type DiffOptions struct {
	Ignores map[string][]string // table name -> column names to ignore ("*" for all)
}

// DiffType is the type of a Difference.
type DiffType string

const (
	DiffMissing        DiffType = "missing"    // the object is only in before
	DiffUnexpected     DiffType = "unexpected" // the object is only in after
	DiffChanged        DiffType = "changed"    // the statements of the object differ
	DiffRecordsChanged DiffType = "records"    // the records of the table differ
)

// Difference is a difference of an object between two states.
type Difference struct {
	Type DiffType
	Ref  dbstate.Ref // the object; the table for DiffRecordsChanged
	// Text is the differing lines of the statements or the records with
	// the context around them: "-" for before, "+" for after and " " for
	// both. Lines far from any change are elided as "...".
	// It is empty for DiffMissing and DiffUnexpected.
	Text string
}

// String returns the difference in a human readable form.
func (d Difference) String() string {
	switch d.Type {
	case DiffMissing:
		return fmt.Sprintf("missing %s %q", d.Ref.Kind, d.Ref.Name)
	case DiffUnexpected:
		return fmt.Sprintf("unexpected %s %q found", d.Ref.Kind, d.Ref.Name)
	case DiffChanged:
		return fmt.Sprintf("%s %q differs:\n%s", d.Ref.Kind, d.Ref.Name, d.Text)
	case DiffRecordsChanged:
		return fmt.Sprintf("records in %q differs:\n%s", d.Ref.Name, d.Text)
	}
	return fmt.Sprintf("%s %s %q:\n%s", d.Type, d.Ref.Kind, d.Ref.Name, d.Text)
}

// Differences is the differences between two states.
type Differences []Difference

// String returns the differences in a human readable form, one per line.
func (ds Differences) String() string {
	ss := make([]string, len(ds))
	for i, d := range ds {
		ss[i] = d.String()
	}
	return strings.Join(ss, "\n")
}

// Diff compares two states and returns the differences, or nil when they are
// the same.
//
// Objects are matched by (dbstate.Kind, Name) and their Stmts are compared line by
// line. dbstate.Records are compared only for the tables whose Stmts are the same.
// Deps, the text metadata and the order of Objects are not compared.
func Diff(before, after *dbstate.State, opt DiffOptions) Differences {
	var ds Differences

	bobjs := make(map[dbstate.Ref]*dbstate.Object, len(before.Objects))
	for _, o := range before.Objects {
		bobjs[o.Ref()] = o
	}
	found := make(map[dbstate.Ref]bool, len(after.Objects))

	for _, a := range after.Objects {
		ref := a.Ref()
		found[ref] = true
		b, ok := bobjs[ref]
		if !ok {
			ds = append(ds, Difference{Type: DiffUnexpected, Ref: ref})
			continue
		}

		bl, al := stmtLines(b.Stmts), stmtLines(a.Stmts)
		edit := anydiff.Diff(bl, al, anydiff.Cmp)
		if edit.Distance() != 0 {
			ds = append(ds, Difference{Type: DiffChanged, Ref: ref, Text: editText(edit, bl, al)})
			continue
		}

		if a.Kind == dbstate.KindTable {
			if text := diffRecords(before.Records[a.Name], after.Records[a.Name], opt.Ignores[a.Name]); text != "" {
				ds = append(ds, Difference{Type: DiffRecordsChanged, Ref: ref, Text: text})
			}
		}
	}

	for _, b := range before.Objects {
		if !found[b.Ref()] {
			ds = append(ds, Difference{Type: DiffMissing, Ref: b.Ref()})
		}
	}

	return ds
}

func stmtLines(stmts []string) []string {
	var lines []string
	for _, s := range stmts {
		lines = append(lines, strings.Split(s, "\n")...)
	}
	return lines
}

// diffRecords returns the Text of the differences of the records, or "" if
// none.
func diffRecords(before, after *dbstate.Records, ignores []string) string {
	if slices.Contains(ignores, "*") {
		return ""
	}
	if before == nil {
		before = &dbstate.Records{}
	}
	if after == nil {
		after = &dbstate.Records{}
	}

	cols := after.Columns
	cmp := func(a, b *dbstate.Row) bool {
		if len(*a) != len(*b) {
			return false
		}
		for i := range *a {
			if i < len(cols) && slices.Contains(ignores, cols[i]) {
				continue
			}
			if (*a)[i] != (*b)[i] {
				return false
			}
		}
		return true
	}

	edit := anydiff.Diff(before.Rows, after.Rows, cmp)
	if edit.Distance() == 0 {
		return ""
	}
	return editText(edit, before.Rows, after.Rows)
}

// editText returns the lines written by writeEdit without the last newline.
func editText[A, B any](edit anydiff.Edit, a []A, b []B) string {
	var sb strings.Builder
	writeEdit(&sb, edit, a, b)
	return strings.TrimSuffix(sb.String(), "\n")
}

// writeEdit writes the changed lines with 2 lines of context around them.
// Lines far from any change are elided as "...".
func writeEdit[A, B any](sb *strings.Builder, edit anydiff.Edit, a []A, b []B) {

	next, stop := iter.Pull(func(yield func(string) bool) {
		i, j := 0, 0
		for _, op := range edit {
			switch op {
			case anydiff.Deletion:
				if !yield(fmt.Sprintf("-%v\n", a[i])) {
					return
				}
				i++
			case anydiff.Addition:
				if !yield(fmt.Sprintf("+%v\n", b[j])) {
					return
				}
				j++
			case anydiff.Keep:
				if !yield(fmt.Sprintf(" %v\n", b[j])) {
					return
				}
				i++
				j++
			}
		}
	})
	defer stop()

	cnt := 0

	buf, ok := next()
	if !ok {
		return
	}
	if buf[0] != ' ' {
		cnt = 2
	}

	for {
		s, ok := next()
		if !ok {
			break
		}
		if s[0] != ' ' {
			cnt = 3
		}

		if cnt > 0 {
			sb.WriteString(buf)
			cnt--
		} else if cnt == 0 {
			sb.WriteString("...\n")
			cnt--
		}

		buf = s
	}

	if cnt >= 1 {
		sb.WriteString(buf)
	}
	if cnt == 0 {
		sb.WriteString("...\n")
	}
}
