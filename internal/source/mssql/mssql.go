// Package mssql runs SQL on SQL Server.
package mssql

import (
	"cmp"
	"context"
	stdsql "database/sql"
	"errors"

	"github.com/golang-sql/sqlexp"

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
	parsed, err := sql.Parse(config.MSSQL, req.Query, out)
	if err != nil {
		return err
	}
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return sql.WriteExecution(out, func() (sql.Execution, error) {
		affected, err := execute(ctx, conn, parsed.Text, func(rows *sql.ScannedRows) error {
			_, err := sql.WriteReturned(out, rows, req.Limit)
			return err
		})
		if err != nil {
			return sql.Execution{}, sql.StatementError(config.MSSQL, err)
		}
		return sql.Execution{RowsAffected: affected}, nil
	})
}

// execute writes the first result that has rows and reads all others, because
// the driver cancels the rest of a batch that is closed early.
func execute(ctx context.Context, conn *stdsql.Conn, text string, write func(*sql.ScannedRows) error) (affected int64, err error) {
	messages := &sqlexp.ReturnMessage{}
	rows, err := conn.QueryContext(ctx, text, messages)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var failure error
	for more := true; more; {
		switch message := messages.Message(ctx).(type) {
		case sqlexp.MsgNext:
			// Next must not be called again once it was false: it would skip the
			// answer of the statement after this one.
			if err := readRows(rows, write); err != nil {
				return 0, err
			}
			write = discard
		case sqlexp.MsgRowsAffected:
			affected += message.Count
		case sqlexp.MsgError:
			failure = cmp.Or(failure, message.Error)
		case sqlexp.MsgNextResultSet:
			more = rows.NextResultSet()
		}
	}
	return affected, cmp.Or(failure, rows.Err(), ctx.Err())
}

func discard(rows *sql.ScannedRows) error {
	for rows.Next() {
	}
	return rows.Err()
}

func readRows(rows *stdsql.Rows, write func(*sql.ScannedRows) error) error {
	scanned, err := sql.ScanRows(rows, chooseWriter)
	if err != nil {
		return err
	}
	return write(scanned)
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
