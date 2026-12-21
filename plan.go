package migsql

import (
	"context"
	"fmt"
)

// Plan returns the files to execute, in order, to move the database to the
// target version (Latest for the latest).
// The names are the paths in the FS.
//
// A database without the '_migrations' table is regarded as empty: the files
// start from the latest snapshot (*.all.sql) up to the target.
// If the target is older than the current, the down files are returned.
//
// Errors:
//   - ErrVersionNotFound: the target is not in the files.
//   - ErrNoSnapshot: the database is empty and no snapshot is up to the target.
//   - ErrNoMigrationRecord: the '_migrations' table has no record.
//   - ErrUnknownVersion: a version to roll back is not in the files.
//   - ErrNoUpDown: a migration to pass through has only a snapshot file.
func (ms *Migrations) Plan(ctx context.Context, q Querier, target int) ([]string, error) {
	ti, err := ms.resolve(target)
	if err != nil {
		return nil, err
	}

	ok, err := ms.d.HasMigrationTable(ctx, q)
	if err != nil {
		return nil, err
	}
	if !ok {
		return fileNamesFromSnapshot(ms.list[:ti+1])
	}

	hists, err := loadHistories(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(hists) == 0 {
		return nil, ErrNoMigrationRecord
	}

	// The migrations recorded in the database but missing in the files are
	// included: they cannot be passed through.
	var migs []*Migration
	for st := range buildStatus(ms.list, hists) {
		migs = append(migs, st.Migration)
	}
	return fileNamesToApply(migs, hists[len(hists)-1].id, ms.list[ti].Version)
}

func findVersion(migs []*Migration, ver int) (int, error) {
	for i := len(migs) - 1; i >= 0; i-- {
		if migs[i].Version == ver {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: %06d", ErrVersionNotFound, ver)
}

// findNext returns the index of the first migration newer than ver.
func findNext(migs []*Migration, ver int) (int, error) {
	for i, m := range migs {
		if m.Version > ver {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: > %06d", ErrVersionNotFound, ver)
}

func findLatestSnapshot(migs []*Migration) (int, error) {
	for i := len(migs) - 1; i >= 0; i-- {
		if migs[i].all != "" {
			return i, nil
		}
	}
	return -1, ErrNoSnapshot
}

// fileNamesFromSnapshot returns the files to make the state of the last
// migration on an empty database.
func fileNamesFromSnapshot(migs []*Migration) ([]string, error) {
	st, err := findLatestSnapshot(migs)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(migs)-st)
	files = append(files, migs[st].all)
	for _, m := range migs[st+1:] {
		if !m.hasUpDown() {
			return nil, m.errNoUpDown()
		}
		files = append(files, m.up)
	}
	return files, nil
}

// fileNamesToApply returns the files to upgrade or downgrade from the
// current version to the target version.
func fileNamesToApply(migs []*Migration, current, target int) ([]string, error) {
	if current == target {
		return nil, nil
	}
	t, err := findVersion(migs, target)
	if err != nil {
		return nil, err
	}

	if current < target {
		c, err := findNext(migs[:t+1], current)
		if err != nil {
			return nil, err
		}
		files := make([]string, 0, t-c+1)
		for _, m := range migs[c : t+1] {
			if !m.hasUpDown() {
				return nil, m.errNoUpDown()
			}
			files = append(files, m.up)
		}
		return files, nil
	}

	c, err := findVersion(migs, current)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, c-t)
	for i := c; i > t; i-- {
		m := migs[i]
		if !m.hasUpDown() {
			return nil, m.errNoUpDown()
		}
		files = append(files, m.down)
	}
	return files, nil
}
