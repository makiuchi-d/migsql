// Package migsql applies the migration SQL files of migy (MySQL) and pigy
// (PostgreSQL) to a database.
//
// The migration files are read from an fs.FS, so they can be embedded in the
// application:
//
//	//go:embed migrations/*.sql
//	var sqlFS embed.FS
//
//	fsys, _ := fs.Sub(sqlFS, "migrations")
//	migs, err := migsql.Load(fsys, migsql.MySQL)
//	...
//	err = migs.Migrate(ctx, db, migsql.Latest, func(file string) {
//		slog.Info("migrate", "file", file)
//	})
package migsql

import (
	"context"
	"database/sql"
	"iter"

	"github.com/makiuchi-d/migsql/dbstate"
	"github.com/makiuchi-d/migsql/internal/mysql"
	"github.com/makiuchi-d/migsql/internal/pg"
)

// Querier runs a query. *sql.DB, *sql.Conn and *sql.Tx satisfy it.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Execer executes a statement. *sql.DB, *sql.Conn and *sql.Tx satisfy it.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// DB is a Querier and an Execer. *sql.DB, *sql.Conn and *sql.Tx satisfy it.
type DB interface {
	Querier
	Execer
}

// Dialect is the knowledge of a database engine.
//
// MySQL and Postgres are provided. Another database can be supported by
// implementing this interface.
type Dialect interface {
	// Statements splits a text of multiple statements into each statement.
	Statements(input []byte) iter.Seq[string]
	// HasMigrationTable reports whether the current database (schema) has
	// the '_migrations' table.
	HasMigrationTable(ctx context.Context, q Querier) (bool, error)
	// TakeSnapshot reads the state of the current database (schema).
	TakeSnapshot(ctx context.Context, q Querier) (*dbstate.Snapshot, error)
	// IgnoreMarker returns the marker of the ignore directives in the down
	// migration files, such as "migy:ignore".
	IgnoreMarker() string
}

var (
	// MySQL is the dialect of MySQL (migy).
	MySQL Dialect = mysqlDialect{}
	// Postgres is the dialect of PostgreSQL (pigy).
	Postgres Dialect = postgresDialect{}
)

// The implementations are functions in the internal packages, which take
// their own Querier: those packages cannot refer to this package, which
// imports them.

type mysqlDialect struct{}

func (mysqlDialect) Statements(input []byte) iter.Seq[string] {
	return mysql.Statements(input)
}

func (mysqlDialect) HasMigrationTable(ctx context.Context, q Querier) (bool, error) {
	return mysql.HasMigrationTable(ctx, q)
}

func (mysqlDialect) TakeSnapshot(ctx context.Context, q Querier) (*dbstate.Snapshot, error) {
	return mysql.TakeSnapshot(ctx, q)
}

func (mysqlDialect) IgnoreMarker() string { return "migy:ignore" }

type postgresDialect struct{}

func (postgresDialect) Statements(input []byte) iter.Seq[string] {
	return pg.Statements(input)
}

func (postgresDialect) HasMigrationTable(ctx context.Context, q Querier) (bool, error) {
	return pg.HasMigrationTable(ctx, q)
}

func (postgresDialect) TakeSnapshot(ctx context.Context, q Querier) (*dbstate.Snapshot, error) {
	return pg.TakeSnapshot(ctx, q)
}

func (postgresDialect) IgnoreMarker() string { return "pigy:ignore" }
