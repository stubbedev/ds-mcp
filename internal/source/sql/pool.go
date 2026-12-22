package sql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	MaxConnections = 8
	IdleTimeout    = 5 * time.Minute
)

func OpenPool(connector driver.Connector) *sql.DB {
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(MaxConnections)
	db.SetMaxIdleConns(MaxConnections)
	db.SetConnMaxIdleTime(IdleTimeout)
	return db
}

// Acquire returns a connection that just answered probe. Connections that a
// restarted server left behind fail it and are replaced.
func Acquire(ctx context.Context, engine config.Engine, db *sql.DB, probe func(context.Context, *sql.Conn) error) (*sql.Conn, error) {
	var stale error
	for range MaxConnections + 1 {
		conn, err := db.Conn(ctx)
		if err != nil {
			return nil, ConnectError(engine, err)
		}
		if stale = probe(ctx, conn); stale == nil {
			return conn, nil
		}
		_ = conn.Close()
		if ctx.Err() != nil {
			break
		}
	}
	return nil, ConnectError(engine, stale)
}

func ConnectError(engine config.Engine, err error) error {
	return fmt.Errorf("connect to %s: %w", engine, err)
}

func StatementError(engine config.Engine, err error) error {
	return fmt.Errorf("run the %s statement: %w", engine, err)
}
