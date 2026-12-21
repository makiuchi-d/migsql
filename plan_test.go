package migsql

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// mig makes a migration with the files.
func mig(ver int, title string, updown, snapshot bool) *Migration {
	m := &Migration{Version: ver, Title: title}
	if updown {
		m.up = m.fileName("up")
		m.down = m.fileName("down")
	}
	if snapshot {
		m.all = m.fileName("all")
	}
	return m
}

func TestFileNamesFromSnapshot(t *testing.T) {
	migs := []*Migration{
		mig(0, "init", false, true),
		mig(10, "first", true, false),
		mig(20, "second", false, true),
		mig(30, "third", true, false),
		mig(40, "fourth", true, false),
	}

	if _, err := fileNamesFromSnapshot(migs[3:]); !errors.Is(err, ErrNoSnapshot) {
		t.Errorf("must be ErrNoSnapshot: %v", err)
	}

	tests := map[string]struct {
		migs []*Migration
		exp  []string
	}{
		"[:2]":  {migs[:2], []string{"000000_init.all.sql", "000010_first.up.sql"}},
		"[2:3]": {migs[2:3], []string{"000020_second.all.sql"}},
		"[:]":   {migs, []string{"000020_second.all.sql", "000030_third.up.sql", "000040_fourth.up.sql"}},
	}
	for name, test := range tests {
		files, err := fileNamesFromSnapshot(test.migs)
		if err != nil {
			t.Errorf("%v: %v", name, err)
			continue
		}
		if d := cmp.Diff(test.exp, files); d != "" {
			t.Errorf("%v: %v", name, d)
		}
	}
}

func TestFileNamesToApply(t *testing.T) {
	migs := []*Migration{
		mig(0, "init", false, true),
		mig(10, "first", true, false),
		mig(20, "second", true, true),
		mig(30, "third", false, true),
		mig(40, "fourth", true, false),
		mig(50, "fifth", true, true),
		mig(60, "dbonly", false, false), // recorded in the database only
	}

	tests := map[string]struct {
		current, target int
		exp             []string
		err             error
	}{
		"0 to 20":  {0, 20, []string{"000010_first.up.sql", "000020_second.up.sql"}, nil},
		"20 to 0":  {20, 0, []string{"000020_second.down.sql", "000010_first.down.sql"}, nil},
		"10 to 10": {10, 10, nil, nil},
		"10 to 40": {10, 40, nil, ErrNoUpDown},
		"30 to 50": {30, 50, []string{"000040_fourth.up.sql", "000050_fifth.up.sql"}, nil},
		"50 to 30": {50, 30, []string{"000050_fifth.down.sql", "000040_fourth.down.sql"}, nil},
		"to none":  {10, 15, nil, ErrVersionNotFound},
		"60 to 50": {60, 50, nil, ErrUnknownVersion},
	}
	for name, test := range tests {
		files, err := fileNamesToApply(migs, test.current, test.target)
		if !errors.Is(err, test.err) {
			t.Errorf("%v: error=%v wants %v", name, err, test.err)
			continue
		}
		if d := cmp.Diff(test.exp, files); d != "" {
			t.Errorf("%v: %v", name, d)
		}
	}
}

func TestBuildStatus(t *testing.T) {
	m0, m10, m30 := mig(0, "init", false, true), mig(10, "first", true, false), mig(30, "third", true, false)
	tm := time.Date(2025, 9, 15, 10, 20, 30, 0, time.UTC)
	hists := []history{
		{0, tm, "init"},
		{10, tm, "first-db"},
		{20, tm, "second"},
	}
	var sts []Status
	for st := range buildStatus([]*Migration{m0, m10, m30}, hists) {
		sts = append(sts, st)
	}
	exp := []Status{
		{Migration: m0, Applied: tm},
		{Migration: m10, Applied: tm, DBTitle: "first-db"},
		{Migration: &Migration{Version: 20, Title: "second"}, Applied: tm},
		{Migration: m30},
	}
	if d := cmp.Diff(exp, sts, cmp.AllowUnexported(Migration{})); d != "" {
		t.Error(d)
	}
}

func TestParseTime(t *testing.T) {
	exp := time.Date(2025, 9, 15, 10, 20, 30, 0, time.UTC)
	for _, v := range []any{exp, []byte("2025-09-15 10:20:30"), "2025-09-15 10:20:30", "2025-09-15T10:20:30Z"} {
		got, err := parseTime(v)
		if err != nil {
			t.Errorf("%v: %v", v, err)
			continue
		}
		if !got.Equal(exp) {
			t.Errorf("%v: %v wants %v", v, got, exp)
		}
	}
	if got, err := parseTime(nil); err != nil || !got.IsZero() {
		t.Errorf("nil: %v, %v", got, err)
	}
	if _, err := parseTime("xxx"); err == nil {
		t.Error("must be an error")
	}
}
