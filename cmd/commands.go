package cmd

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/migsqltest"
)

// InitFile is the name of the initial migration file.
const InitFile = "000000_init.all.sql"

// Init writes the initial migration file, which creates the '_migrations' table.
// An existing file is overwritten only with --force.
func (t *Tool) Init(f *Flags) error {
	path := filepath.Join(f.Dir, InitFile)
	flag := os.O_CREATE | os.O_RDWR | os.O_TRUNC
	if !f.Force {
		flag |= os.O_EXCL
	}
	_, _ = fmt.Fprintln(f.Out(), "writing:", path)
	file, err := os.OpenFile(path, flag, 0666)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	_, err = fmt.Fprint(file, t.signature(), "\n\n", t.InitSQL)
	return err
}

func nextVer(n int) int {
	return n + 10 - n%10
}

// Create writes a new pair of up/down migration files.
// The version is --target, or the next multiple of 10 of the latest.
func (t *Tool) Create(f *Flags, title string) error {
	if title == "" {
		return errors.New("title is required")
	}
	ms, err := t.load(f)
	if err != nil {
		return err
	}

	ver := f.Target
	if ver == migsql.Latest {
		for m := range ms.Backward() {
			ver = nextVer(m.Version)
			break
		}
	} else if m, ok := ms.Find(ver); ok {
		return fmt.Errorf("%w: %06d %v", migsql.ErrDuplicateVersion, ver, m.Title)
	}

	data := struct {
		Version int
		Title   string
	}{ver, title}
	sig := t.signature() + "\n"
	up := fmt.Sprintf("%06d_%s.up.sql", ver, title)
	down := fmt.Sprintf("%06d_%s.down.sql", ver, title)
	if err := writeTemplate(f, up, sig+t.UpTemplate, data); err != nil {
		return err
	}
	return writeTemplate(f, down, sig+t.DownTemplate, data)
}

func writeTemplate(f *Flags, name, tmpl string, data any) error {
	tm, err := template.New(name).Parse(tmpl)
	if err != nil {
		return err
	}
	path := filepath.Join(f.Dir, name)
	_, _ = fmt.Fprintln(f.Out(), "writing:", path)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0666)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return tm.Execute(file, data)
}

// Check checks the migration of --target.
func (t *Tool) Check(ctx context.Context, f *Flags) error {
	ms, err := t.load(f)
	if err != nil {
		return err
	}
	diff, err := migsqltest.Check(ctx, ms, f.Target, t.OpenTemp, f.Out())
	if err != nil {
		return err
	}
	if len(diff) > 0 {
		fmt.Println(diff)
		fmt.Println("check failed")
		return ExitError(1)
	}
	return nil
}

// CheckFrom checks each migration from `from` to --target, from the oldest.
// Each check runs in a subprocess to release the in-process database.
func (t *Tool) CheckFrom(ctx context.Context, f *Flags, from int) error {
	to := f.Target
	if to != migsql.Latest && from > to {
		return fmt.Errorf("--from (%06d) must be less than %06d", from, to)
	}
	ms, err := t.load(f)
	if err != nil {
		return err
	}
	if _, ok := ms.Find(from); !ok {
		return fmt.Errorf("%w: %06d", migsql.ErrVersionNotFound, from)
	}
	if to != migsql.Latest {
		if _, ok := ms.Find(to); !ok {
			return fmt.Errorf("%w: %06d", migsql.ErrVersionNotFound, to)
		}
	}

	var vers []int
	for m := range ms.Backward() {
		if m.Version < from {
			break
		}
		if to == migsql.Latest || m.Version <= to {
			vers = append(vers, m.Version)
		}
	}
	slices.Reverse(vers)

	args := []string{"check", "-t", "", "--dir", f.Dir}
	if f.Quiet {
		args = append(args, "-q")
	}
	for _, ver := range vers {
		_, _ = fmt.Fprintf(f.Out(), "==== check %06d\n", ver)
		args[2] = strconv.Itoa(ver)
		c := exec.CommandContext(ctx, os.Args[0], args...)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			if c.ProcessState != nil {
				return ExitError(c.ProcessState.ExitCode())
			}
			return err
		}
	}
	return nil
}

// Snapshot writes the *.all.sql of --target.
// An existing file is overwritten only with --force.
func (t *Tool) Snapshot(ctx context.Context, f *Flags) error {
	ms, err := t.load(f)
	if err != nil {
		return err
	}
	var mig *migsql.Migration
	if f.Target == migsql.Latest {
		for m := range ms.Backward() {
			mig = m
			break
		}
	} else if m, ok := ms.Find(f.Target); ok {
		mig = m
	} else {
		return fmt.Errorf("%w: %06d", migsql.ErrVersionNotFound, f.Target)
	}
	name, exists := mig.SnapshotFile()
	path := filepath.Join(f.Dir, name)
	if exists && !f.Force {
		return fmt.Errorf("file exists: %s", path)
	}

	var buf bytes.Buffer
	fmt.Fprint(&buf, t.signature(), "\n\n")
	if err := migsqltest.Snapshot(ctx, ms, mig.Version, t.OpenTemp, &buf, f.Out()); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(f.Out(), "writing:", path)
	return os.WriteFile(path, buf.Bytes(), 0666)
}

// List prints the files to apply to reach --target.
func (t *Tool) List(ctx context.Context, f *Flags, db *sql.DB) error {
	ms, err := t.load(f)
	if err != nil {
		return err
	}
	files, err := ms.Plan(ctx, db, f.Target)
	if err != nil {
		return err
	}
	for _, file := range files {
		fmt.Println(filepath.Join(f.Dir, file))
	}
	return nil
}

// Status prints the status of each migration. db can be nil.
func (t *Tool) Status(ctx context.Context, f *Flags, db *sql.DB) error {
	ms, err := t.load(f)
	if err != nil {
		return err
	}
	sts, err := ms.Status(ctx, db)
	if err != nil {
		return err
	}
	var b []byte
	for _, st := range sts {
		b = append(formatStatus(b, st), '\n')
	}
	_, err = os.Stdout.Write(b)
	return err
}

func formatStatus(b []byte, st migsql.Status) []byte {
	m := st.Migration
	b = fmt.Appendf(b, "%06d\t", m.Version)
	if _, ok := m.UpFile(); ok {
		b = fmt.Append(b, "⏫⏬")
	} else {
		b = fmt.Append(b, "　　")
	}
	if _, ok := m.SnapshotFile(); ok {
		b = fmt.Append(b, "⏺\t")
	} else {
		b = fmt.Append(b, "　\t")
	}
	if st.IsApplied() {
		b = st.Applied.AppendFormat(b, "✅2006-01-02 15:04:05\t")
	} else {
		b = fmt.Append(b, "　0000-00-00 --:--:--\t")
	}
	if st.DBTitle == "" {
		b = fmt.Appendf(b, "%q", m.Title)
	} else {
		b = fmt.Appendf(b, "⚠%q DB:%q", m.Title, st.DBTitle)
	}
	return b
}

// Apply applies the migration files to reach --target after a confirmation.
func (t *Tool) Apply(ctx context.Context, f *Flags, db *sql.DB, yes bool) error {
	ms, err := t.load(f)
	if err != nil {
		return err
	}
	files, err := ms.Plan(ctx, db, f.Target)
	if err != nil {
		return err
	}
	out := f.Out()
	if len(files) == 0 {
		_, _ = fmt.Fprintln(out, "Nothing to do.")
		return nil
	}
	if !yes {
		fmt.Println("The following migration files will be applied:")
		for _, file := range files {
			fmt.Println(" -", file)
		}
		fmt.Print("Do you want to continue? [y/N]: ")
		s := bufio.NewScanner(os.Stdin)
		s.Scan()
		in := strings.ToLower(strings.TrimSpace(s.Text()))
		if in != "y" && in != "yes" {
			fmt.Println("Abort.")
			return ExitError(1)
		}
	}
	return ms.Migrate(ctx, db, f.Target, func(file string) {
		_, _ = fmt.Fprintln(out, "applying:", file)
	})
}

// OpenDumpFile returns a temporary database where the dump file is applied.
func (t *Tool) OpenDumpFile(ctx context.Context, path string) (*sql.DB, error) {
	input, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	db, err := t.OpenTemp(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	for s := range t.Dialect.Statements(input) {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
	}
	return db, nil
}
