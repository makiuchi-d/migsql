// Package tempmysql provides temporary MySQL databases by go-mysql-server
// running in the process.
package tempmysql

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"

	"github.com/dolthub/go-mysql-server/driver"
	"github.com/dolthub/go-mysql-server/memory"
	gms "github.com/dolthub/go-mysql-server/sql"
)

var count atomic.Int64

// Open returns a new empty in-process database.
// It can be given to migsqltest as an OpenFunc.
//
// Every connection of the returned *sql.DB has the database selected, so a
// new connection of the pool works as well as the first one.
func Open(ctx context.Context) (*sql.DB, error) {
	name := fmt.Sprintf("tmp%d", count.Add(1))
	db := memory.NewDatabase(name)
	p := &provider{name: name, pro: memory.NewDBProvider(db)}
	conn, err := driver.New(p, nil).OpenConnector(name)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(conn), nil
}

// provider resolves the database and makes the sessions using it.
type provider struct {
	name string
	pro  *memory.DbProvider
}

var _ driver.ProviderWithSessionBuilder = (*provider)(nil)

func (p *provider) Resolve(dsn string, options *driver.Options) (string, gms.DatabaseProvider, error) {
	return p.name, p.pro, nil
}

func (p *provider) NewSession(ctx context.Context, id uint32, conn *driver.Connector) (gms.Session, error) {
	s := memory.NewSession(gms.NewBaseSessionWithVariables(conn.EngineVariables()), p.pro)
	s.SetCurrentDatabase(p.name)
	return s, nil
}
