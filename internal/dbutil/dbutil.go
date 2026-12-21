// Package dbutil provides the helpers of database/sql for the dialects.
package dbutil

import (
	"context"
	"database/sql"
	"fmt"
)

// Querier runs a query. migsql.Querier satisfies it.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Each calls fn for each row of the query.
func Each(ctx context.Context, q Querier, query string, args []any, fn func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Row scans the first row of the query into dest.
// It returns sql.ErrNoRows if there is no row.
func Row(ctx context.Context, q Querier, query string, args []any, dest ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return rows.Close()
}

// Strings returns the values of the first column.
func Strings(ctx context.Context, q Querier, query string, args ...any) ([]string, error) {
	var ss []string
	err := Each(ctx, q, query, args, func(rows *sql.Rows) error {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		ss = append(ss, s)
		return nil
	})
	return ss, err
}

// Named scans the current row and returns the values of the named columns.
// It is for the statements whose columns are not fixed, such as SHOW.
func Named(rows *sql.Rows, names ...string) ([]sql.NullString, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	res := make([]sql.NullString, len(names))
	for i, n := range names {
		j := indexOf(cols, n)
		if j < 0 {
			return nil, fmt.Errorf("no column %q in %q", n, cols)
		}
		res[i] = vals[j]
	}
	return res, nil
}

func indexOf(ss []string, s string) int {
	for i, v := range ss {
		if v == s {
			return i
		}
	}
	return -1
}
