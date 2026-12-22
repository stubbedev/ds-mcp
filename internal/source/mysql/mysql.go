// Package mysql runs SQL on MySQL and MariaDB.
package mysql

import (
	"context"
	stdsql "database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/go-sql-driver/mysql"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

const (
	readConnectionID = "SELECT CONNECTION_ID()"
	killStatement    = "KILL %d"

	errNoSuchThread     = 1094
	errNotPreparable    = 1295
	listTablesOf        = sql.ListTables + " FROM "
	describe            = "DESCRIBE "
	nameQuote           = "`"
	fieldColumnPosition = 0
)

var _ source.Source = (*Source)(nil)

type Source struct {
	engine    config.Engine
	connector driver.Connector
	db        *stdsql.DB
	dialer    dial.Dialer
	database  string
	log       *slog.Logger
	kills     sync.WaitGroup
}

func New(cfg config.Source, dialer dial.Dialer, log *slog.Logger) (*Source, error) {
	connector, err := newConnector(cfg, dialer)
	if err != nil {
		return nil, err
	}
	return &Source{
		engine:    cfg.Engine,
		connector: connector,
		db:        sql.OpenPool(connector),
		dialer:    dialer,
		database:  cfg.Database,
		log:       log,
	}, nil
}

func (s *Source) Close() error {
	s.kills.Wait()
	return errors.Join(s.db.Close(), s.dialer.Close())
}

func (s *Source) Ping(ctx context.Context) error {
	session, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer session.close(ctx)
	if _, err := session.conn.ExecContext(ctx, sql.PingStatement); err != nil {
		return sql.StatementError(s.engine, err)
	}
	return nil
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.ParseRead(s.engine, req.Query, out)
	if err != nil {
		return err
	}
	return s.read(ctx, text, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.WriteTable(out, rows, req.Limit)
	})
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.Parse(s.engine, req.Query, out)
	if err != nil {
		return err
	}
	session, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer session.close(ctx)
	done, err := session.conn.ExecContext(ctx, text)
	if err != nil {
		return sql.StatementError(s.engine, err)
	}
	affected, err := done.RowsAffected()
	if err != nil {
		return sql.StatementError(s.engine, err)
	}
	inserted, err := done.LastInsertId()
	if err != nil {
		return sql.StatementError(s.engine, err)
	}
	id := uint64(inserted) //nolint:gosec // the driver passes an unsigned id through a signed integer
	sql.Execution{RowsAffected: affected, LastInsertID: &id}.Write(out)
	return nil
}

// Schema builds its statements from quoted names, because SHOW and DESCRIBE
// take no parameters.
func (s *Source) Schema(ctx context.Context, database, table string, out *result.Encoder) error {
	if database == "" {
		database = s.database
	}
	if table != "" {
		out.SetTables(table)
		name := quoteName(table)
		if database != "" {
			name = quoteName(database) + "." + name
		}
		return s.read(ctx, describe+name, func(rows *sql.ScannedRows) (sql.Written, error) {
			return sql.Description{Engine: s.engine, Table: table, NameColumn: fieldColumnPosition}.Write(out, rows)
		})
	}
	list := sql.ListTables
	if database != "" {
		list = listTablesOf + quoteName(database)
	}
	return s.read(ctx, list, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.WriteTables(out, s.engine, rows)
	})
}

func quoteName(name string) string {
	return nameQuote + strings.ReplaceAll(name, nameQuote, nameQuote+nameQuote) + nameQuote
}

func (s *Source) read(ctx context.Context, text string, write func(*sql.ScannedRows) (sql.Written, error)) error {
	session, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer session.close(ctx)
	if err := session.read(ctx, text, write); err != nil {
		return sql.StatementError(s.engine, err)
	}
	return nil
}

// session is a pooled connection whose statement can be stopped on the server.
type session struct {
	source  *Source
	conn    *stdsql.Conn
	id      uint64
	stopped bool
}

func (s *Source) open(ctx context.Context) (*session, error) {
	opened := &session{source: s}
	conn, err := sql.Acquire(ctx, s.engine, s.db, func(ctx context.Context, conn *stdsql.Conn) error {
		return conn.QueryRowContext(ctx, readConnectionID).Scan(&opened.id)
	})
	opened.conn = conn
	return opened, err
}

func (s *session) read(ctx context.Context, text string, write func(*sql.ScannedRows) (sql.Written, error)) (err error) {
	open, release, err := s.query(ctx, text)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := release(); err == nil && !s.stopped {
			err = closeErr
		}
	}()
	rows, err := sql.ScanRows(open, chooseWriter)
	if err != nil {
		return err
	}
	written, err := write(rows)
	if written.Truncated || err != nil {
		return errors.Join(err, s.stop())
	}
	return nil
}

// query prepares the statement: the binary protocol keeps all digits of a
// FLOAT, which the text protocol rounds. A few statements cannot be prepared.
func (s *session) query(ctx context.Context, text string) (rows *stdsql.Rows, release func() error, err error) {
	prepared, err := s.conn.PrepareContext(ctx, text)
	if serverError(err, errNotPreparable) {
		rows, err = s.conn.QueryContext(ctx, text)
		if err != nil {
			return nil, nil, err
		}
		return rows, rows.Close, nil
	}
	if err != nil {
		return nil, nil, err
	}
	rows, err = prepared.QueryContext(ctx)
	if err != nil {
		return nil, nil, errors.Join(err, prepared.Close())
	}
	return rows, func() error { return errors.Join(rows.Close(), prepared.Close()) }, nil
}

func serverError(err error, number uint16) bool {
	answer, ok := errors.AsType[*mysql.MySQLError](err)
	return ok && answer.Number == number
}

// stop closes the network connection, because closing the rows would first
// read everything the server still has to send.
func (s *session) stop() error {
	s.stopped = true
	return s.conn.Raw(func(connection any) error {
		closer, ok := connection.(driver.Conn)
		if !ok {
			return unexpectedConnection(connection)
		}
		_ = closer.Close()
		return nil
	})
}

// close returns the connection to the pool. The server does not notice that a
// client is gone while it computes, so an unfinished statement is killed.
func (s *session) close(ctx context.Context) {
	_ = s.conn.Close()
	if s.stopped || ctx.Err() != nil {
		s.source.kills.Go(func() { s.source.kill(context.WithoutCancel(ctx), s.id) })
	}
}

func (s *Source) kill(ctx context.Context, id uint64) {
	ctx, cancel := context.WithTimeout(ctx, sql.StopTimeout)
	defer cancel()
	if err := s.tryKill(ctx, id); err != nil && !serverError(err, errNoSuchThread) {
		sql.WarnNotStopped(s.log, err)
	}
}

func (s *Source) tryKill(ctx context.Context, id uint64) error {
	conn, err := s.connector.Connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return execute(ctx, conn, fmt.Sprintf(killStatement, id))
}
