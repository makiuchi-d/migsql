// Package temppg provides temporary PostgreSQL databases by pgmem, a
// PostgreSQL server running in the process.
package temppg

import (
	"context"
	"database/sql"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/shibukawa/pgmem"
)

// Server is an in-process PostgreSQL server.
// It is started on the first Open, and stopped by Close.
type Server struct {
	mu     sync.Mutex
	server *pgmem.Server
	err    error
}

// New returns a Server. The server is not started yet.
func New() *Server {
	return &Server{}
}

func (s *Server) start() (*pgmem.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil && s.err == nil {
		s.server, s.err = pgmem.Start(context.Background(), pgmem.Options{})
	}
	return s.server, s.err
}

// Open returns an empty database of the server.
// The server is started on the first call. Later calls empty the same
// database, so the databases returned before are emptied too.
//
// s.Open can be given to migsqltest as an OpenFunc.
func (s *Server) Open(ctx context.Context) (*sql.DB, error) {
	srv, err := s.start()
	if err != nil {
		return nil, err
	}
	cfg, err := pgx.ParseConfig(srv.DSN())
	if err != nil {
		return nil, err
	}
	cfg.DialFunc = srv.Dial
	db := stdlib.OpenDB(*cfg)

	for _, q := range []string{
		"DROP SCHEMA IF EXISTS public CASCADE",
		"CREATE SCHEMA public",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return db, nil
}

// Close stops the server if started.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil {
		return nil
	}
	err := s.server.Close()
	s.server = nil
	return err
}
