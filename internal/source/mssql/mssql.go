// Package mssql runs SQL on SQL Server.
package mssql

import (
	"context"
	stdsql "database/sql"
	"errors"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

var _ source.Source = (*Source)(nil)

type Source struct {
	db     *stdsql.DB
	dialer dial.Dialer
}

func New(cfg config.Source, dialer dial.Dialer) (*Source, error) {
	opened, err := newConnector(cfg, dialer)
	if err != nil {
		return nil, err
	}
	return &Source{db: sql.OpenPool(opened), dialer: dialer}, nil
}

func (s *Source) Close() error { return errors.Join(s.db.Close(), s.dialer.Close()) }

func (s *Source) Ping(ctx context.Context) error {
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	return conn.Close()
}

// acquire probes the connection, which also resets the session that an earlier
// statement may have changed.
func (s *Source) acquire(ctx context.Context) (*stdsql.Conn, error) {
	return sql.Acquire(ctx, config.MSSQL, s.db, func(ctx context.Context, conn *stdsql.Conn) error {
		_, err := conn.ExecContext(ctx, sql.PingStatement)
		return err
	})
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.ParseRead(config.MSSQL, req.Query, out)
	if err != nil {
		return err
	}
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return read(ctx, conn, statement{text: text}, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.WriteTable(out, rows, req.Limit)
	})
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.Parse(config.MSSQL, req.Query, out)
	if err != nil {
		return err
	}
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	done, err := conn.ExecContext(ctx, text)
	if err != nil {
		return sql.StatementError(config.MSSQL, err)
	}
	affected, err := done.RowsAffected()
	if err != nil {
		return sql.StatementError(config.MSSQL, err)
	}
	sql.Execution{RowsAffected: affected}.Write(out)
	return nil
}

type statement struct {
	text       string
	parameters []any
}

// read closes the rows of a truncated result, at which the driver tells the
// server to stop.
func read(ctx context.Context, conn *stdsql.Conn, query statement, write func(*sql.ScannedRows) (sql.Written, error)) error {
	open, err := conn.QueryContext(ctx, query.text, query.parameters...)
	if err != nil {
		return sql.StatementError(config.MSSQL, err)
	}
	defer func() { _ = open.Close() }()
	rows, err := sql.ScanRows(open, chooseWriter)
	if err == nil {
		_, err = write(rows)
	}
	if err != nil {
		return sql.StatementError(config.MSSQL, err)
	}
	return nil
}
