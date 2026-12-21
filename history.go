package migsql

import (
	"context"
	"fmt"
	"iter"
	"reflect"
	"time"
)

// Status is the state of a migration: the file and the record in the database.
type Status struct {
	// Migration is the migration file. A migration recorded in the database
	// but missing in the files has only the Version and the Title.
	Migration *Migration
	// Applied is the time recorded in the database; zero if not applied.
	Applied time.Time
	// DBTitle is the title recorded in the database if it differs from the
	// title of the file.
	DBTitle string
}

// IsApplied reports whether the migration is recorded in the database.
func (s Status) IsApplied() bool {
	return !s.Applied.IsZero()
}

// Status returns the status of each migration, from the oldest to the latest.
//
// If q is nil (including a nil *sql.DB), the database is not read and no
// migration is applied.
func (ms *Migrations) Status(ctx context.Context, q Querier) ([]Status, error) {
	var hists []history
	if !isNil(q) {
		ok, err := ms.d.HasMigrationTable(ctx, q)
		if err != nil {
			return nil, err
		}
		if ok {
			hists, err = loadHistories(ctx, q)
			if err != nil {
				return nil, err
			}
		}
	}
	var sts []Status
	for st := range buildStatus(ms.list, hists) {
		sts = append(sts, st)
	}
	return sts, nil
}

// CurrentVersion returns the version of the last migration applied to the
// database.
//
// It returns ErrNoMigrationTable if the database has no '_migrations' table,
// and ErrNoMigrationRecord if the table has no record.
func (ms *Migrations) CurrentVersion(ctx context.Context, q Querier) (int, error) {
	ok, err := ms.d.HasMigrationTable(ctx, q)
	if err != nil {
		return -1, err
	}
	if !ok {
		return -1, ErrNoMigrationTable
	}
	hists, err := loadHistories(ctx, q)
	if err != nil {
		return -1, err
	}
	if len(hists) == 0 {
		return -1, ErrNoMigrationRecord
	}
	return hists[len(hists)-1].id, nil
}

// history is a record of the '_migrations' table.
type history struct {
	id      int
	applied time.Time
	title   string
}

func loadHistories(ctx context.Context, q Querier) ([]history, error) {
	rows, err := q.QueryContext(ctx, "SELECT id, applied, title FROM _migrations ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var hists []history
	for rows.Next() {
		var h history
		var applied any
		var title *string
		if err := rows.Scan(&h.id, &applied, &title); err != nil {
			return nil, err
		}
		if h.applied, err = parseTime(applied); err != nil {
			return nil, fmt.Errorf("_migrations.applied of %06d: %w", h.id, err)
		}
		if title != nil {
			h.title = *title
		}
		hists = append(hists, h)
	}
	return hists, rows.Err()
}

// parseTime converts the value of '_migrations.applied'.
// The MySQL driver returns a DATETIME as a text without parseTime=true.
func parseTime(v any) (time.Time, error) {
	switch v := v.(type) {
	case nil:
		return time.Time{}, nil
	case time.Time:
		return v, nil
	case []byte:
		return parseTimeText(string(v))
	case string:
		return parseTimeText(v)
	}
	return time.Time{}, fmt.Errorf("unsupported type %T", v)
}

func parseTimeText(s string) (time.Time, error) {
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z07",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q", s)
}

// buildStatus merges the migration files and the records in version order.
func buildStatus(migs []*Migration, hists []history) iter.Seq[Status] {
	return func(yield func(Status) bool) {
		var i, j int
		for i < len(migs) || j < len(hists) {
			var st Status
			switch {
			case j >= len(hists) || (i < len(migs) && migs[i].Version < hists[j].id):
				st = Status{Migration: migs[i]}
				i++
			case i >= len(migs) || migs[i].Version > hists[j].id:
				h := hists[j]
				st = Status{
					Migration: &Migration{Version: h.id, Title: h.title},
					Applied:   h.applied,
				}
				j++
			default:
				m, h := migs[i], hists[j]
				st = Status{Migration: m, Applied: h.applied}
				if m.Title != h.title {
					st.DBTitle = h.title
				}
				i++
				j++
			}
			if !yield(st) {
				return
			}
		}
	}
}

// isNil reports whether v is nil or holds a nil pointer, such as a nil
// *sql.DB in a Querier.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return rv.IsNil()
	}
	return false
}
