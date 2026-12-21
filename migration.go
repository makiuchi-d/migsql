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

// The errors of the migration files, returned by Load.
var (
	// ErrNoMigration means that the FS has no migration file.
	ErrNoMigration = errors.New("no migration file")
	// ErrDuplicateVersion means that two files of the same kind have the
	// same version.
	ErrDuplicateVersion = errors.New("duplicate version")
	// ErrTitleMismatch means that the files of the same version have
	// different titles.
	ErrTitleMismatch = errors.New("title mismatch")
	// ErrMissingFile means that only one of the up/down files exists.
	ErrMissingFile = errors.New("missing file")
	// ErrInvalidIgnore means that an ignore directive is malformed.
	ErrInvalidIgnore = errors.New("invalid ignore directive")
)

// The errors on planning the migration.
var (
	// ErrVersionNotFound means that the given version is not in the files.
	ErrVersionNotFound = errors.New("version not found")
	// ErrNoSnapshot means that the database is empty and there is no
	// snapshot file (*.all.sql) to start from.
	ErrNoSnapshot = errors.New("no snapshot file")
	// ErrUnknownVersion means that a version applied to the database is not
	// in the files, so it cannot be rolled back.
	// The database may be newer than the files.
	ErrUnknownVersion = errors.New("version applied to the database is not in the files")
	// ErrNoUpDown means that a migration to pass through has no up/down
	// files, only a snapshot file.
	ErrNoUpDown = errors.New("no up/down migration")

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

// errNoUpDown returns the error of passing through m without up/down files.
func (m *Migration) errNoUpDown() error {
	if m.all == "" {
		// recorded in the database but not in the files
		return fmt.Errorf("%w: %06d", ErrUnknownVersion, m.Version)
	}
	return fmt.Errorf("%w: %06d", ErrNoUpDown, m.Version)
}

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
		return -1, fmt.Errorf("%w: %06d", ErrVersionNotFound, target)
	}
	return i, nil
}
