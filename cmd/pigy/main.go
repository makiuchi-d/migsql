// pigy is a standalone database migration helper for PostgreSQL.
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/spf13/cobra"

	"github.com/makiuchi-d/migsql"
	"github.com/makiuchi-d/migsql/cmd"
	"github.com/makiuchi-d/migsql/tempdb/temppg"
)

const name = "pigy"

var (
	server = temppg.New()
	tool   = &cmd.Tool{
		Name:         name,
		Dialect:      migsql.Postgres,
		InitSQL:      initSQL,
		UpTemplate:   upTemplate,
		DownTemplate: downTemplate,
		OpenTemp:     server.Open,
	}
	flags cmd.Flags

	dbHost string
	dbPort int
	dbUser string
	dbName string

	checkFrom int
	applyYes  bool
)

var root = &cobra.Command{
	Use:           name,
	Short:         "A standalone database migration helper for PostgreSQL",
	SilenceErrors: true,
	SilenceUsage:  true,
	Version:       cmd.Version(),
	PersistentPostRunE: func(c *cobra.Command, args []string) error {
		return server.Close()
	},
}

func main() {
	cmd.Main(root)
}

func init() {
	// -d is the database name as psql, so --dir has no shorthand.
	flags.AddPersistentFlags(root, "")

	cmdInit := &cobra.Command{
		Use:   "init",
		Short: "Generate the initial migration SQL file",
		Long: `Generate the initial migration SQL file.
This file sets up the initial state of the database,
including the _migrations table used to track applied migrations.`,
		RunE: func(c *cobra.Command, args []string) error {
			return tool.Init(&flags)
		},
	}
	flags.AddFlagForce(cmdInit)

	cmdCreate := &cobra.Command{
		Use:   "create [flags] <TITLE>",
		Short: "Create a new pair of up/down SQL migration files",
		Long: `Create a new pair of up/down SQL migration files.
The up file defines the forward migration. The down file contains
the corresponding rollback, ensuring changes can be reversed.`,
		RunE: func(c *cobra.Command, args []string) error {
			return tool.Create(&flags, title(args))
		},
	}
	flags.AddFlagTarget(cmdCreate)

	cmdCheck := &cobra.Command{
		Use:   "check [flags]",
		Short: "Check if an up/down migration pair is reversible and its snapshot matches",
		Long: `Check if an up/down migration pair is reversible.
Applies the up migration to a temporary database and then rolls it back
using the down migration to verify that no differences remain.
If the migration has a snapshot file (*.all.sql), also verifies that it
reproduces the state after the up migration.`,
		RunE: func(c *cobra.Command, args []string) error {
			if checkFrom >= 0 {
				return tool.CheckFrom(c.Context(), &flags, checkFrom)
			}
			return tool.Check(c.Context(), &flags)
		},
	}
	flags.AddFlagTarget(cmdCheck)
	cmd.VerVarP(cmdCheck.Flags(), &checkFrom, "from", "", "", "check each migration from this to --target")

	cmdSnapshot := &cobra.Command{
		Use:   "snapshot",
		Short: "Generate a SQL snapshot at the specified migration point",
		Long: `Applies up migrations sequentially and generates a SQL file
that reproduces the database state at that point.`,
		RunE: func(c *cobra.Command, args []string) error {
			return tool.Snapshot(c.Context(), &flags)
		},
	}
	flags.AddFlagTarget(cmdSnapshot)
	flags.AddFlagForce(cmdSnapshot)

	cmdList := &cobra.Command{
		Use:   "list [flags] [DUMP_FILE | -d DBNAME]",
		Short: "List migration files needed to reach the target state",
		Long: `Lists migration files needed to reach the target migration version by
comparing the migration directory with the database or dump file.
The database is connected when any of -d, -h, -p and -U is given.`,
		RunE: func(c *cobra.Command, args []string) error {
			db, err := openDBOrDumpFile(c, args)
			if err != nil {
				return err
			}
			if db == nil {
				return errors.New("data source or dump file is required")
			}
			defer func() { _ = db.Close() }()
			return tool.List(c.Context(), &flags, db)
		},
	}
	flags.AddFlagTarget(cmdList)
	addFlagsForDB(cmdList)

	cmdStatus := &cobra.Command{
		Use:   "status [flags] [DUMP_FILE | -d DBNAME]",
		Short: "Show the status of each migration",
		Long: `Show the status of each migration.
Compares migration files with the given database or dump file
and summarizes their current status.
The database is connected when any of -d, -h, -p and -U is given.`,
		RunE: func(c *cobra.Command, args []string) error {
			db, err := openDBOrDumpFile(c, args)
			if err != nil {
				return err
			}
			if db != nil {
				defer func() { _ = db.Close() }()
			}
			return tool.Status(c.Context(), &flags, db)
		},
	}
	addFlagsForDB(cmdStatus)

	cmdApply := &cobra.Command{
		Use:   "apply [flags] [-d DBNAME]",
		Short: "Apply migration files to reach the target database state",
		Long: `Apply migration files to the target database in order.
Continues from the last applied migration and moves forward or backward
to match the target migration version.
This command requires a live database connection.
The connection parameters not given by the flags are taken from the
environment variables (PGHOST, PGPORT, PGUSER, PGDATABASE, PGPASSWORD, ...)
and the password file (~/.pgpass) as libpq does.`,
		RunE: func(c *cobra.Command, args []string) error {
			db, err := openDB()
			if err != nil {
				return err
			}
			defer func() { _ = db.Close() }()
			return tool.Apply(c.Context(), &flags, db, applyYes)
		},
	}
	flags.AddFlagTarget(cmdApply)
	addFlagsForDB(cmdApply)
	cmdApply.Flags().BoolVarP(&applyYes, "yes", "y", false, `assume "yes" as answer to all prompts`)

	cmdVersion := &cobra.Command{
		Use:   "version",
		Short: "Show version",
		RunE: func(c *cobra.Command, args []string) error {
			fmt.Println(name, "version", cmd.Version())
			return nil
		},
	}

	root.AddCommand(cmdInit, cmdCreate, cmdCheck, cmdSnapshot, cmdList, cmdStatus, cmdApply, cmdVersion)
}

// addFlagsForDB adds the connection flags compatible with psql.
// There is no password flag: use PGPASSWORD or ~/.pgpass.
func addFlagsForDB(c *cobra.Command) {
	fs := c.Flags()
	fs.StringVarP(&dbHost, "host", "h", "", "database server host (PGHOST)")
	fs.IntVarP(&dbPort, "port", "p", 0, "database server port (PGPORT)")
	fs.Lookup("port").DefValue = "5432"
	fs.StringVarP(&dbUser, "username", "U", "", "database user name (PGUSER)")
	fs.StringVarP(&dbName, "dbname", "d", "", "database name, or a connection URI / conninfo string (PGDATABASE)")
}

func openDBOrDumpFile(c *cobra.Command, args []string) (*sql.DB, error) {
	fs := c.Flags()
	if fs.Changed("dbname") || fs.Changed("host") || fs.Changed("port") || fs.Changed("username") {
		return openDB()
	}
	if len(args) > 0 {
		return tool.OpenDumpFile(c.Context(), args[0])
	}
	return nil, nil
}

func openDB() (*sql.DB, error) {
	cs, err := connString(dbName, dbHost, dbPort, dbUser)
	if err != nil {
		return nil, err
	}
	return sql.Open("pgx", cs)
}

// connString builds the connection string for pgx.
// dbname may be a URI or a conninfo string as psql -d accepts;
// then host, port and user override it.
// The parameters left empty are taken from the environment by pgx.
func connString(dbname, host string, port int, user string) (string, error) {
	if strings.HasPrefix(dbname, "postgres://") || strings.HasPrefix(dbname, "postgresql://") {
		u, err := url.Parse(dbname)
		if err != nil {
			return "", err
		}
		h, p := u.Hostname(), u.Port()
		if host != "" {
			h = host
		}
		if port != 0 {
			p = strconv.Itoa(port)
		}
		u.Host = h
		if p != "" {
			u.Host += ":" + p
		}
		if user != "" {
			if pw, ok := u.User.Password(); ok {
				u.User = url.UserPassword(user, pw)
			} else {
				u.User = url.User(user)
			}
		}
		return u.String(), nil
	}

	var kv []string
	if strings.Contains(dbname, "=") {
		kv = append(kv, dbname)
	} else if dbname != "" {
		kv = append(kv, "dbname="+quoteConnValue(dbname))
	}
	if host != "" {
		kv = append(kv, "host="+quoteConnValue(host))
	}
	if port != 0 {
		kv = append(kv, "port="+strconv.Itoa(port))
	}
	if user != "" {
		kv = append(kv, "user="+quoteConnValue(user))
	}
	return strings.Join(kv, " "), nil
}

func quoteConnValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'"
}

// title returns the title argument of create.
func title(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
