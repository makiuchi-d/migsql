package migsql

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var reFileName = regexp.MustCompile(`^([0-9]+)_(.*)\.(up|down|all)\.sql$`)

func parseFileName(name string) (ver int, title, kind string, ok bool) {
	m := reFileName.FindStringSubmatch(name)
	if m == nil {
		return 0, "", "", false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, "", "", false
	}
	return n, m[2], m[3], true
}

// Load reads the migration files in the top directory of fsys:
// NNNNNN_title.up.sql, NNNNNN_title.down.sql and NNNNNN_title.all.sql.
//
// The ignore directives (d.IgnoreMarker()) are read from the down files.
func Load(fsys fs.FS, d Dialect) (*Migrations, error) {
	if d == nil {
		return nil, errors.New("nil Dialect")
	}
	ents, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}

	mm := make(map[int]*Migration)
	for _, ent := range ents {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		ver, title, kind, ok := parseFileName(name)
		if !ok {
			continue
		}

		m, ok := mm[ver]
		if !ok {
			m = &Migration{Version: ver, Title: title}
			mm[ver] = m
		}
		var p *string
		switch kind {
		case "up":
			p = &m.up
		case "down":
			p = &m.down
		case "all":
			p = &m.all
		}
		if *p != "" {
			return nil, fmt.Errorf("%w: %s, %s", ErrDuplicateVersion, *p, name)
		}
		if title != m.Title {
			return nil, fmt.Errorf("%w: %06d %q, %q", ErrTitleMismatch, ver, m.Title, title)
		}
		*p = name
	}

	if len(mm) == 0 {
		return nil, ErrNoMigration
	}

	reIgnore, err := regexp.Compile(`\s` + regexp.QuoteMeta(d.IgnoreMarker()) + `\s+(.*)`)
	if err != nil {
		return nil, err
	}

	ms := &Migrations{fsys: fsys, d: d}
	for _, ver := range slices.Sorted(maps.Keys(mm)) {
		m := mm[ver]
		if m.up == "" && m.down != "" {
			return nil, fmt.Errorf("%w: %s", ErrMissingFile, m.fileName("up"))
		}
		if m.up != "" && m.down == "" {
			return nil, fmt.Errorf("%w: %s", ErrMissingFile, m.fileName("down"))
		}
		m.ignores = make(map[string][]string)
		if m.down != "" {
			if err := readIgnores(m.ignores, fsys, m.down, reIgnore); err != nil {
				return nil, fmt.Errorf("%v: %w", m.down, err)
			}
		}
		ms.list = append(ms.list, m)
	}
	return ms, nil
}

// readIgnores reads the ignore directives:
//
//	-- migy:ignore table1.column1, table1.column2 table2.*
func readIgnores(igs map[string][]string, fsys fs.FS, name string, re *regexp.Regexp) error {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return err
	}
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		for f := range strings.FieldsSeq(m[1]) {
			tc := strings.Split(strings.TrimSuffix(f, ","), ".")
			if len(tc) != 2 {
				return fmt.Errorf("%w: %v", ErrInvalidIgnore, strings.TrimSpace(m[0]))
			}
			igs[tc[0]] = append(igs[tc[0]], tc[1])
		}
	}
	return nil
}
