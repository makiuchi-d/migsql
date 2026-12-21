package migsql

import (
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"slices"
)

// Latest is the target version meaning the latest migration.
const Latest = -1

var (
	ErrNoMigration      = errors.New("no migration found")
	ErrDuplicateVersion = errors.New("duplicate version")
	ErrMissingFile      = errors.New("missing")
	ErrTitleMismatch    = errors.New("title mismatch")
	ErrInvalidFormat    = errors.New("invalid format")
	ErrSequenceGap      = errors.New("sequence gap")

	// ErrNoMigrationTable means that the database has no '_migrations' table:
	// the database is empty.
	ErrNoMigrationTable = errors.New("no '_migrations' table")
	// ErrNoMigrationRecord means that the '_migrations' table has no record.
	ErrNoMigrationRecord = errors.New("no record in '_migrations' table")
)

// Migration is a migration: a pair of up/down files and/or a snapshot file
// (*.all.sql) of the same version.
type Migration struct {
	Version int
	Title   string

	up, down, all string // the file names; "" if not exist
	ignores       map[string][]string
}

func (m *Migration) fileName(kind string) string {
	return fmt.Sprintf("%06d_%s.%s.sql", m.Version, m.Title, kind)
}

// UpFile returns the name of the up migration file.
// name is always set; exists reports whether the file exists.
func (m *Migration) UpFile() (name string, exists bool) {
	if m.up != "" {
		return m.up, true
	}
	return m.fileName("up"), false
}

// DownFile returns the name of the down migration file.
// name is always set; exists reports whether the file exists.
func (m *Migration) DownFile() (name string, exists bool) {
	if m.down != "" {
		return m.down, true
	}
	return m.fileName("down"), false
}

// SnapshotFile returns the name of the snapshot file (*.all.sql).
// name is always set; exists reports whether the file exists.
func (m *Migration) SnapshotFile() (name string, exists bool) {
	if m.all != "" {
		return m.all, true
	}
	return m.fileName("all"), false
}

// Ignores returns the columns to ignore on checking the up/down migration,
// written by the ignore directives in the down file.
// The key is a table name, and the value is the column names ("*" for all).
func (m *Migration) Ignores() map[string][]string {
	igs := make(map[string][]string, len(m.ignores))
	for t, cols := range m.ignores {
		igs[t] = slices.Clone(cols)
	}
	return igs
}

func (m *Migration) hasUpDown() bool { return m.up != "" }

// Migrations is the migration files in an fs.FS with the dialect to apply them.
type Migrations struct {
	fsys fs.FS
	d    Dialect
	list []*Migration // sorted by the version
}

// FS returns the fs.FS given to Load.
func (ms *Migrations) FS() fs.FS { return ms.fsys }

// Dialect returns the Dialect given to Load.
func (ms *Migrations) Dialect() Dialect { return ms.d }

// Backward returns the migrations from the latest to the oldest.
func (ms *Migrations) Backward() iter.Seq[*Migration] {
	return func(yield func(*Migration) bool) {
		for _, m := range slices.Backward(ms.list) {
			if !yield(m) {
				return
			}
		}
	}
}

// Last returns the latest migration.
func (ms *Migrations) Last() *Migration {
	return ms.list[len(ms.list)-1]
}

// Find returns the migration of the version.
func (ms *Migrations) Find(ver int) (*Migration, bool) {
	i, ok := ms.index(ver)
	if !ok {
		return nil, false
	}
	return ms.list[i], true
}

func (ms *Migrations) index(ver int) (int, bool) {
	return slices.BinarySearchFunc(ms.list, ver, func(m *Migration, n int) int { return m.Version - n })
}

// resolve returns the index of the target version (Latest for the latest).
func (ms *Migrations) resolve(target int) (int, error) {
	if target == Latest {
		return len(ms.list) - 1, nil
	}
	i, ok := ms.index(target)
	if !ok {
		return -1, fmt.Errorf("%w: version=%06d", ErrNoMigration, target)
	}
	return i, nil
}
