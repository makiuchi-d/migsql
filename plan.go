package migsql

import (
	"context"
	"fmt"
)

// Plan returns the files to execute, in order, to move the database to the
// target number (Latest for the latest).
// The names are the paths in the FS.
//
// A database without the '_migrations' table is regarded as empty: the files
// start from the latest snapshot (*.all.sql) up to the target.
// If the table has no record, Plan returns ErrNoMigrationRecord.
// If the target is older than the current, the down files are returned.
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
	return fileNamesToApply(migs, hists[len(hists)-1].id, ms.list[ti].Number)
}

func findNumber(migs []*Migration, num int) (int, error) {
	for i := len(migs) - 1; i >= 0; i-- {
		if migs[i].Number == num {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: number=%06d", ErrNoMigration, num)
}

// findNext returns the index of the first migration newer than num.
func findNext(migs []*Migration, num int) (int, error) {
	for i, m := range migs {
		if m.Number > num {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: number > %06d", ErrNoMigration, num)
}

func findLatestSnapshot(migs []*Migration) (int, error) {
	for i := len(migs) - 1; i >= 0; i-- {
		if migs[i].all != "" {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: no snapshot (*.all.sql)", ErrNoMigration)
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
			return nil, fmt.Errorf("%w: number=%06d", ErrSequenceGap, m.Number)
		}
		files = append(files, m.up)
	}
	return files, nil
}

// fileNamesToApply returns the files to upgrade or downgrade from the
// current number to the target number.
func fileNamesToApply(migs []*Migration, current, target int) ([]string, error) {
	if current == target {
		return nil, nil
	}
	t, err := findNumber(migs, target)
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
				return nil, fmt.Errorf("%w: number=%06d", ErrSequenceGap, m.Number)
			}
			files = append(files, m.up)
		}
		return files, nil
	}

	c, err := findNumber(migs, current)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, c-t)
	for i := c; i > t; i-- {
		m := migs[i]
		if !m.hasUpDown() {
			return nil, fmt.Errorf("%w: number=%06d", ErrSequenceGap, m.Number)
		}
		files = append(files, m.down)
	}
	return files, nil
}
